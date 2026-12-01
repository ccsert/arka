package apt

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

func compressedControlTar(t *testing.T, name, fields string, extra int) []byte {
	t.Helper()
	var b bytes.Buffer
	var zipper io.WriteCloser
	var err error
	switch name {
	case "control.tar.xz":
		zipper, err = xz.NewWriter(&b)
	case "control.tar.zst":
		zipper, err = zstd.NewWriter(&b, zstd.WithEncoderConcurrency(1))
	default:
		t.Fatalf("unknown test control compressor: %s", name)
	}
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(zipper)
	if err := tw.WriteHeader(&tar.Header{Name: "./control", Mode: 0644, Size: int64(len(fields))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, fields); err != nil {
		t.Fatal(err)
	}
	if extra > 0 {
		if err := tw.WriteHeader(&tar.Header{Name: "./postinst", Mode: 0755, Size: int64(extra)}); err != nil {
			t.Fatal(err)
		}
		chunk := make([]byte, 32<<10)
		for remaining := extra; remaining > 0; remaining -= len(chunk) {
			if _, err := tw.Write(chunk[:min(len(chunk), remaining)]); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAPTCompressedControlUploadIndexAndDownload(t *testing.T) {
	const fields = "Package: native\nVersion: 1.2-3\nArchitecture: amd64\nDescription: native compression\nDepends: libc6\n"
	const canonical = "pool/main/n/native/native_1.2-3_amd64.deb"
	for _, name := range []string{"control.tar.xz", "control.tar.zst"} {
		t.Run(name, func(t *testing.T) {
			d, rt := New(), newRuntime()
			repo := repository("host", domain.RepoTypeHosted)
			raw := debWithControl(t, name, compressedControlTar(t, name, fields, 0))
			digest := fmt.Sprintf("%x", sha256.Sum256(raw))
			request(t, d, rt, repo, http.MethodPut, "different_9.0_arm64.deb", raw, nil, http.StatusCreated)
			index := request(t, d, rt, repo, http.MethodGet, "dists/stable/main/binary-amd64/Packages", nil, nil, http.StatusOK)
			stanzas := parseControl(index.Body.Bytes())
			if len(stanzas) != 1 {
				t.Fatalf("unexpected Packages index: %s", index.Body.String())
			}
			for field, expected := range map[string]string{
				"package": "native", "version": "1.2-3", "architecture": "amd64",
				"depends": "libc6", "description": "native compression", "filename": canonical,
				"sha256": digest, "size": strconv.Itoa(len(raw)),
			} {
				if stanzas[0][field] != expected {
					t.Errorf("%s = %q, want %q", field, stanzas[0][field], expected)
				}
			}
			got := request(t, d, rt, repo, http.MethodGet, canonical, nil, nil, http.StatusOK)
			if sum := fmt.Sprintf("%x", sha256.Sum256(got.Body.Bytes())); sum != digest {
				t.Fatalf("download SHA-256 = %s, want %s", sum, digest)
			}
		})
	}
}

func TestAPTRejectsOversizedCompressedControl(t *testing.T) {
	const fields = "Package: native\nVersion: 1.2-3\nArchitecture: amd64\nDescription: native compression\n"
	for _, name := range []string{"control.tar.xz", "control.tar.zst"} {
		t.Run(name, func(t *testing.T) {
			d, rt := New(), newRuntime()
			repo := repository("host", domain.RepoTypeHosted)
			for _, tc := range []struct {
				name, fields, errorText string
				extra                   int
			}{
				{"control file", fields + strings.Repeat("a", maxControlFileBytes), "Debian control file exceeds the size limit", 0},
				{"trailing tar entry", fields, "Debian control archive exceeds the decompressed size limit", maxControlArchiveBytes},
			} {
				t.Run(tc.name, func(t *testing.T) {
					raw := debWithControl(t, name, compressedControlTar(t, name, tc.fields, tc.extra))
					res := request(t, d, rt, repo, http.MethodPut, "native_1.2-3_amd64.deb", raw, nil, http.StatusBadRequest)
					if !strings.Contains(res.Body.String(), tc.errorText) || len(rt.assets[repo.ID]) != 0 {
						t.Fatalf("expected no stored package and error %q, got %q", tc.errorText, res.Body.String())
					}
				})
			}
		})
	}
}
