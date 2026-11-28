package scanner

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func prepareTarget(ctx context.Context, work, filename string, budget *int64) (string, error) {
	var kind string
	for _, ext := range []string{".tar.gz", ".tgz", ".tar.bz2", ".tar", ".zip"} {
		if strings.HasSuffix(filename, ext) {
			kind = ext
			break
		}
	}
	if kind == "" {
		return "file:" + filename, nil
	}
	dest := filepath.Join(work, "content")
	if err := os.Mkdir(dest, 0700); err != nil {
		return "", err
	}
	extractor := &archiveExtractor{ctx: ctx, dir: dest, budget: budget}
	source := filepath.Join(work, filename)
	if kind == ".zip" {
		reader, err := zip.OpenReader(source)
		if err != nil {
			return "", err
		}
		defer reader.Close()
		for _, entry := range reader.File {
			if err := extractor.zipEntry(entry); err != nil {
				return "", err
			}
		}
	} else {
		if err := extractor.tarEntries(source, kind); err != nil {
			return "", err
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "oci-layout")); err == nil {
		return "oci-dir:content", nil
	}
	return "dir:content", nil
}

type archiveExtractor struct {
	ctx     context.Context
	dir     string
	budget  *int64
	entries int
}

func (a *archiveExtractor) allowEntry() error {
	a.entries++
	if a.entries > 50_000 {
		return errDisk
	}
	return a.ctx.Err()
}

func (a *archiveExtractor) zipEntry(entry *zip.File) error {
	if err := a.allowEntry(); err != nil {
		return err
	}
	if !entry.Mode().IsRegular() || strings.HasSuffix(entry.Name, "/") {
		return nil
	}
	if entry.UncompressedSize64 > uint64(*a.budget) {
		return errDisk
	}
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	return a.write(entry.Name, int64(entry.UncompressedSize64), reader)
}

func (a *archiveExtractor) tarEntries(source, kind string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	var decoded io.Reader = file
	switch kind {
	case ".tar.gz", ".tgz":
		gz, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gz.Close()
		decoded = gz
	case ".tar.bz2":
		decoded = bzip2.NewReader(file)
	}
	// Limit the entire decoded stream too, including skipped payloads, padding,
	// and extension headers parsed internally by archive/tar.
	stream := &io.LimitedReader{R: contextReader{a.ctx, decoded}, N: *a.budget + (32 << 20)}
	reader := tar.NewReader(stream)
	for {
		entry, err := reader.Next()
		if stream.N == 0 {
			return errDisk
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err := a.allowEntry(); err != nil {
			return err
		}
		if entry.Typeflag == tar.TypeReg {
			if err := a.write(entry.Name, entry.Size, reader); err != nil {
				return err
			}
		}
	}
}

func (a *archiveExtractor) write(name string, size int64, source io.Reader) error {
	name = strings.TrimPrefix(name, "./")
	if !fs.ValidPath(name) || strings.Contains(name, "\\") || name == "." || path.IsAbs(name) {
		return fmt.Errorf("unsupported archive path")
	}
	if size < 0 || size > *a.budget {
		return errDisk
	}
	target := filepath.Join(a.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(file, io.LimitReader(contextReader{a.ctx, source}, size+1))
	closeErr := file.Close()
	*a.budget -= n
	if n != size && copyErr == nil {
		return fmt.Errorf("archive member size mismatch")
	}
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}
