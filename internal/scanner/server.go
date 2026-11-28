package scanner

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ccsert/arka/internal/buildinfo"
	"github.com/ccsert/arka/internal/scanner/wire"
)

type Server struct {
	cfg                         Config
	version                     string
	tools                       *engine
	disk                        disk
	tokenHash                   [sha256.Size]byte
	admitted, running           chan struct{}
	toolchain                   atomic.Pointer[toolchainStatus]
	importFailed                atomic.Bool
	queueRejected, diskRejected atomic.Uint64
}

func New(cfg Config) (*Server, error) {
	if err := os.MkdirAll(cfg.WorkDir, 0700); err != nil {
		return nil, err
	}
	if cfg.DBDir != "" {
		db, err := filepath.Abs(cfg.DBDir)
		if err != nil {
			return nil, err
		}
		if db == cfg.WorkDir || strings.HasPrefix(db, cfg.WorkDir+string(os.PathSeparator)) {
			return nil, errors.New("Grype database must be outside the scanner workspace")
		}
		cfg.DBDir = db
	}
	for _, bin := range []*string{&cfg.Syft, &cfg.Grype} {
		if strings.ContainsRune(*bin, os.PathSeparator) {
			absolute, err := filepath.Abs(*bin)
			if err != nil {
				return nil, err
			}
			*bin = absolute
		}
	}
	return &Server{
		cfg: cfg, version: buildinfo.Current().Version,
		tools: &engine{cfg: cfg}, disk: disk{cfg: cfg}, tokenHash: sha256.Sum256([]byte(cfg.Token)),
		admitted: make(chan struct{}, cfg.MaxConcurrent+cfg.MaxQueue),
		running:  make(chan struct{}, cfg.MaxConcurrent),
	}, nil
}

func (s *Server) RefreshLoop(ctx context.Context) {
	if s.cfg.DBArchive != "" {
		importCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		err := s.tools.importDB(importCtx)
		cancel()
		if err != nil {
			s.importFailed.Store(true)
			slog.Error("scanner offline database import failed", "error", err)
		}
	}
	refresh := func() {
		check, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		s.tools.dbMu.Lock()
		defer s.tools.dbMu.Unlock()
		if s.cfg.DBAutoUpdate && !s.importFailed.Load() {
			if _, err := s.tools.command(check, s.cfg.WorkDir, s.cfg.Grype, "db", "update"); err != nil {
				slog.Warn("scanner database update failed", "error", err)
			}
		}
		chain, err := s.tools.status(check)
		if err != nil {
			slog.Warn("scanner readiness check failed", "error", err)
		}
		s.toolchain.Store(&chain)
	}
	refresh()
	ticker := time.NewTicker(s.cfg.DBPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+wire.HealthPath, s.health)
	mux.HandleFunc("GET "+wire.ReadyPath, s.health)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET "+wire.StatusPath, func(w http.ResponseWriter, r *http.Request) {
		if s.authenticate(w, r) {
			s.health(w, r)
		}
	})
	mux.HandleFunc("POST "+wire.ScanPath, s.scan)
	return mux
}

func (s *Server) status(chain toolchainStatus) wire.Status {
	free, used, reserved, err := s.disk.snapshot()
	active := len(s.running)
	st := wire.Status{
		Toolchain: chain.Toolchain,
		Version:   s.version,
		Active:    active, MaxConcurrent: s.cfg.MaxConcurrent, QueueDepth: max(0, len(s.admitted)-active), MaxQueueDepth: s.cfg.MaxQueue,
		DiskAvailableBytes: free, DiskUsedBytes: used, DiskReservedBytes: reserved, DiskQuotaBytes: s.cfg.DiskQuota,
		QueueRejectedTotal: s.queueRejected.Load(), DiskRejectedTotal: s.diskRejected.Load(),
	}
	st.DiskReady = err == nil && max(used, reserved)+s.cfg.MaxWorkspace <= s.cfg.DiskQuota &&
		free >= s.cfg.MinFree+reserved+s.cfg.MaxWorkspace
	switch {
	case chain.importFailed:
		st.Reason = "offline database archive import failed"
	case chain.SyftVersion == "" || chain.GrypeVersion == "":
		st.Reason = "scanner toolchain unavailable"
	case chain.dbState == dbExpired:
		st.Reason = "vulnerability database expired"
	case chain.dbState == dbMissing:
		st.Reason = "vulnerability database missing"
	case !chain.DBReady:
		st.Reason = "vulnerability database unavailable or invalid"
	case err != nil || free <= s.cfg.MinFree:
		st.Reason = "scanner filesystem unavailable or full"
	default:
		st.Ready = true
	}
	return st
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	st := s.status(s.currentToolchain(time.Now()))
	code := http.StatusOK
	if r.URL.Path == wire.ReadyPath && !st.Ready {
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, st)
}

func (s *Server) metrics(w http.ResponseWriter, _ *http.Request) {
	now := time.Now()
	chain := s.currentToolchain(now)
	st := s.status(chain)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "arka_scanner_active %d\narka_scanner_queue_depth %d\narka_scanner_queue_rejected_total %d\n"+
		"arka_scanner_disk_rejected_total %d\narka_scanner_disk_available_bytes %d\narka_scanner_disk_used_bytes %d\narka_scanner_disk_reserved_bytes %d\narka_scanner_disk_quota_bytes %d\n",
		st.Active, st.QueueDepth, st.QueueRejectedTotal, st.DiskRejectedTotal, st.DiskAvailableBytes, st.DiskUsedBytes, st.DiskReservedBytes, st.DiskQuotaBytes)
	writeDatabaseMetrics(w, chain, s.cfg.DBMaxAge, now)
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) bool {
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(bearer))
	if ok && subtle.ConstantTimeCompare(hash[:], s.tokenHash[:]) == 1 {
		return true
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	reject(w, http.StatusUnauthorized, "scanner authentication required")
	return false
}

func (s *Server) scan(w http.ResponseWriter, r *http.Request) {
	if !s.authenticate(w, r) {
		return
	}
	filename, digest := r.Header.Get(wire.FilenameHeader), r.Header.Get(wire.DigestHeader)
	if !validDigest(digest) || filename != wire.InputName(filename) {
		reject(w, http.StatusBadRequest, "invalid artifact filename or SHA-256")
		return
	}
	if r.ContentLength > s.cfg.MaxArtifact {
		reject(w, http.StatusRequestEntityTooLarge, "artifact exceeds scanner input limit")
		return
	}
	chain := s.currentToolchain(time.Now())
	if !chain.DBReady || chain.SyftVersion == "" || chain.GrypeVersion == "" {
		reject(w, http.StatusServiceUnavailable, "scanner toolchain or vulnerability database is unavailable")
		return
	}
	select {
	case s.admitted <- struct{}{}:
		defer func() { <-s.admitted }()
	default:
		s.queueRejected.Add(1)
		reject(w, http.StatusTooManyRequests, "scanner queue is full")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	select {
	case s.running <- struct{}{}:
		defer func() { <-s.running }()
	case <-ctx.Done():
		reject(w, http.StatusServiceUnavailable, "scanner queue wait expired")
		return
	}
	release, err := s.disk.reserve()
	if err != nil {
		s.scanningFailed(w, err)
		return
	}
	defer release()

	work, err := os.MkdirTemp(s.cfg.WorkDir, "scan-")
	if err != nil {
		s.scanningFailed(w, err)
		return
	}
	defer os.RemoveAll(work)
	ctx, stopWatch := s.disk.watch(ctx, work)
	defer stopWatch()
	if deadline, ok := ctx.Deadline(); ok {
		_ = http.NewResponseController(w).SetReadDeadline(deadline)
	}
	result, err := s.scanArtifact(ctx, r.Body, work, filename, digest, chain.Toolchain)
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if err != nil {
		s.scanningFailed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

var (
	errInputLimit = errors.New("artifact exceeds scanner input limit")
	errDigest     = errors.New("artifact SHA-256 mismatch")
)

func (s *Server) scanArtifact(ctx context.Context, input io.Reader, work, filename, digest string, chain wire.Toolchain) (wire.Result, error) {
	file, err := os.OpenFile(filepath.Join(work, filename), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return wire.Result{}, err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(contextReader{ctx, input}, s.cfg.MaxArtifact+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return wire.Result{}, err
	}
	if n > s.cfg.MaxArtifact {
		return wire.Result{}, errInputLimit
	}
	if digest != hex.EncodeToString(hash.Sum(nil)) {
		return wire.Result{}, errDigest
	}
	budget := s.cfg.MaxWorkspace - n
	target, err := prepareTarget(ctx, work, filename, &budget)
	if err != nil {
		return wire.Result{}, err
	}
	result, err := s.tools.scan(ctx, work, target, budget, chain)
	result.SHA256, result.Profile = digest, wire.InputProfile(filename)
	return result, err
}

func (s *Server) scanningFailed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errDisk), errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		s.diskRejected.Add(1)
		reject(w, http.StatusServiceUnavailable, errDisk.Error())
	case errors.Is(err, errInputLimit):
		reject(w, http.StatusRequestEntityTooLarge, errInputLimit.Error())
	case errors.Is(err, errDigest):
		reject(w, http.StatusBadRequest, errDigest.Error())
	default:
		slog.Warn("scanner job failed", "error", err)
		reject(w, http.StatusServiceUnavailable, "scanner could not produce a result")
	}
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func validDigest(digest string) bool {
	_, err := hex.DecodeString(digest)
	return err == nil && len(digest) == 2*sha256.Size && strings.ToLower(digest) == digest
}

func reject(w http.ResponseWriter, code int, message string) {
	if code == http.StatusTooManyRequests || code == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "5")
	}
	writeJSON(w, code, wire.Problem{Message: message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
