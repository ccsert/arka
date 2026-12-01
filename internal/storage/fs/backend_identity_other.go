//go:build !unix

package fs

import "os"

// An unsupported directory identity must defer legacy physical deletion.
func directoryIdentity(os.FileInfo) string { return "" }
