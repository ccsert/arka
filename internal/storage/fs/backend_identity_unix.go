//go:build unix

package fs

import (
	"fmt"
	"os"
	"syscall"

	"github.com/ccsert/arka/internal/spi"
)

func directoryIdentity(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || stat.Ino == 0 {
		return ""
	}
	return spi.BlobBackendIdentity("fs", fmt.Sprint(stat.Dev), fmt.Sprint(stat.Ino))
}
