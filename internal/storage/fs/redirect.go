package fs

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/ccsert/arka/internal/spi"
)

var redirectSegment = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

func (cfg *Config) validateRedirect() error {
	if cfg.FSAccelHeader == "" {
		cfg.FSAccelHeader = "X-Accel-Redirect"
	}
	switch cfg.FSAccelHeader {
	case "X-Accel-Redirect":
		if !strings.HasPrefix(cfg.FSAccelPrefix, "/") || len(cfg.FSAccelPrefix) > 512 {
			return errors.New("fsAccelPrefix must be an absolute internal URI prefix")
		}
		cfg.FSAccelPrefix = strings.TrimSuffix(cfg.FSAccelPrefix, "/")
		for part := range strings.SplitSeq(strings.TrimPrefix(cfg.FSAccelPrefix, "/"), "/") {
			if !redirectSegment.MatchString(part) {
				return errors.New("fsAccelPrefix contains an unsafe URI segment")
			}
		}
	case "X-Sendfile":
		if cfg.FSAccelPrefix != "" {
			return errors.New("fsAccelPrefix applies only to X-Accel-Redirect")
		}
	default:
		return errors.New("invalid fsAccelHeader")
	}
	return nil
}

func (s *Store) InternalRedirect(digest string) (string, string, bool) {
	if s.redirectHeader == "" || !hexSHA256Re.MatchString(digest) {
		return "", "", false
	}
	shard := filepath.Join(digest[:2], digest[2:4], digest)
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return "", "", false
	}
	file := filepath.Join(root, shard)
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil || resolved != file {
		return "", "", false
	}
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	if s.redirectHeader == "X-Accel-Redirect" {
		return s.redirectHeader, s.redirectPrefix + "/" + filepath.ToSlash(shard), true
	}
	if strings.IndexFunc(file, unicode.IsControl) >= 0 || strings.TrimSpace(file) != file {
		return "", "", false
	}
	return s.redirectHeader, file, true
}

var _ spi.InternalRedirectBlobStore = (*Store)(nil)
