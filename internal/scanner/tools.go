package scanner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/scanner/wire"
)

type engine struct {
	cfg  Config
	dbMu sync.RWMutex
}

type toolOutput struct {
	bytes.Buffer
	limit int
}

func (b *toolOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		return 0, errors.New("scanner tool output limit exceeded")
	}
	return b.Buffer.Write(p)
}

func (e *engine) command(ctx context.Context, dir, bin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	// Run with a controlled working directory and explicit tool config. The
	// staged package cannot contribute a Grype or Syft config file.
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir,
		"XDG_CACHE_HOME=" + dir, "TMPDIR=" + dir, "TMP=" + dir, "TEMP=" + dir,
		"SYFT_CHECK_FOR_APP_UPDATE=false", "GRYPE_CHECK_FOR_APP_UPDATE=false",
		"SYFT_JAVA_USE_NETWORK=false", "GRYPE_EXTERNAL_SOURCES_ENABLE=false",
		"GRYPE_DB_AUTO_UPDATE=false", "GRYPE_DB_VALIDATE_BY_HASH_ON_START=true",
		"GRYPE_DB_VALIDATE_AGE=" + strconv.FormatBool(e.cfg.DBValidateAge),
		"GRYPE_DB_MAX_ALLOWED_BUILT_AGE=" + e.cfg.DBMaxAge.String()}
	for _, name := range []string{"GRYPE_DB_UPDATE_URL",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		if value, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+value)
		}
	}
	if e.cfg.DBDir != "" {
		cmd.Env = append(cmd.Env, "GRYPE_DB_CACHE_DIR="+e.cfg.DBDir)
	}
	var out = toolOutput{limit: wire.MaxOutputBytes}
	var stderr = toolOutput{limit: 8 << 10}
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.Bytes(), fmt.Errorf("%s %s: %w: %s", filepath.Base(bin), args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out.Bytes(), nil
}

func (e *engine) status(ctx context.Context) (toolchainStatus, error) {
	t := toolchainStatus{Toolchain: wire.Toolchain{DBAutoUpdate: e.cfg.DBAutoUpdate}, dbState: dbError}
	toolVersion := func(bin string) (string, error) {
		raw, err := e.command(ctx, e.cfg.WorkDir, bin, "version", "-o", "json")
		if err != nil {
			return "", err
		}
		var info struct{ Version string }
		if json.Unmarshal(raw, &info) != nil || info.Version == "" {
			return "", fmt.Errorf("invalid %s version response", filepath.Base(bin))
		}
		return info.Version, nil
	}
	syft, syftErr := toolVersion(e.cfg.Syft)
	grype, grypeErr := toolVersion(e.cfg.Grype)
	t.SyftVersion, t.GrypeVersion = syft, grype

	raw, statusErr := e.command(ctx, e.cfg.WorkDir, e.cfg.Grype, "db", "status", "-o", "json")
	var db wire.GrypeDB
	if err := json.Unmarshal(raw, &db); err == nil {
		t.DBSchema, t.DBBuiltAt, t.DBVersion = db.Schema, db.Built, installedDBVersion(db)
		switch {
		case statusErr == nil && t.DBVersion != "":
			t.dbState = dbReady
		case db.Schema == "" && db.Built.IsZero() && (db.Error == "database does not exist" || strings.HasPrefix(db.Error, "database not found at ")):
			t.dbState = dbMissing
		case db.Schema != "" && !db.Built.IsZero() && e.cfg.DBValidateAge && time.Since(db.Built) > e.cfg.DBMaxAge && isGrypeAgeError(db.Error):
			t.dbState = dbExpired
		}
	}
	if t.dbState != dbReady && statusErr == nil {
		statusErr = errors.New("invalid vulnerability database metadata")
	}
	return t, errors.Join(syftErr, grypeErr, statusErr)
}

func isGrypeAgeError(message string) bool {
	// Grype emits a newline-separated error when age and integrity both fail.
	return strings.HasPrefix(message, "the vulnerability database was built ") &&
		strings.Contains(message, " ago (max allowed age is ") && !strings.Contains(message, "\n")
}

func (e *engine) importDB(ctx context.Context) error {
	if e.cfg.DBArchive == "" {
		return nil
	}
	f, err := os.Open(e.cfg.DBArchive)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.MkdirAll(e.cfg.DBDir, 0700); err != nil {
		return err
	}
	staging, err := os.MkdirTemp(e.cfg.DBDir, ".arka-import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	archive := filepath.Join(staging, filepath.Base(e.cfg.DBArchive))
	staged, err := os.OpenFile(archive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(staged, hash), contextReader{ctx, f})
	if err := errors.Join(copyErr, staged.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != e.cfg.DBArchiveSHA256 {
		return errors.New("Grype database archive SHA-256 mismatch")
	}
	_, err = e.command(ctx, e.cfg.WorkDir, e.cfg.Grype, "db", "import", archive)
	return err
}

func (e *engine) scan(ctx context.Context, work, target string, budget int64, chain wire.Toolchain) (wire.Result, error) {
	var result wire.Result
	sbom, err := e.command(ctx, work, e.cfg.Syft, "scan", target, "-o", "syft-json")
	if err != nil {
		return result, err
	}
	if int64(len(sbom)) > budget {
		return result, errDisk
	}
	native := filepath.Join(work, "catalog.syft.json")
	if err := os.WriteFile(native, sbom, 0600); err != nil {
		return result, err
	}
	result.CycloneDX, err = e.command(ctx, work, e.cfg.Syft, "convert", native, "-o", "cyclonedx-json")
	if err != nil {
		return result, err
	}
	result.SPDX, err = e.command(ctx, work, e.cfg.Syft, "convert", native, "-o", "spdx-json")
	if err != nil {
		return result, err
	}
	e.dbMu.RLock()
	defer e.dbMu.RUnlock()
	raw, err := e.command(ctx, work, e.cfg.Grype, "sbom:"+native, "-o", "json")
	if err != nil {
		return result, err
	}
	findings, db, err := wire.DecodeGrype(raw)
	if err != nil {
		return result, err
	}
	chain.DBVersion, chain.DBSchema, chain.DBBuiltAt = installedDBVersion(db), db.Schema, db.Built
	if chain.DBVersion == "" {
		return result, errors.New("Grype report did not identify the vulnerability database")
	}
	result.Toolchain, result.Findings = chain, findings
	return result, nil
}

func installedDBVersion(db wire.GrypeDB) string {
	base := db.Version()
	if base == "" || db.Path == "" {
		return ""
	}
	// Grype has already verified this hash against the installed SQLite file.
	file, err := os.Open(filepath.Join(filepath.Dir(db.Path), "import.json"))
	if err != nil {
		return ""
	}
	defer file.Close()
	var metadata struct{ Digest string }
	if err := json.NewDecoder(io.LimitReader(file, 64<<10)).Decode(&metadata); err != nil || metadata.Digest == "" {
		return ""
	}
	return base + "/" + metadata.Digest
}
