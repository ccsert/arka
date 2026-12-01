package apt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/klauspost/compress/zstd"
	"github.com/ulikunitz/xz"
)

const (
	maxControlArchiveBytes = 16 << 20
	maxControlFileBytes    = 1 << 20
)

type control map[string]string

var (
	packageName = regexp.MustCompile("^[a-z0-9][a-z0-9+.-]*$")
	debVersion  = regexp.MustCompile("^[0-9][a-zA-Z0-9.+:~-]*$")
	slug        = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]*$")
	fieldName   = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9-]*$")
)

func (c control) valid() bool {
	return packageName.MatchString(c["package"]) && debVersion.MatchString(c["version"]) && slug.MatchString(c["architecture"])
}

func filenameControl(filename string) control {
	name := strings.Split(strings.TrimSuffix(path.Base(filename), ".deb"), "_")
	if !strings.HasSuffix(filename, ".deb") || len(name) != 3 {
		return nil
	}
	return control{"package": name[0], "version": name[1], "architecture": name[2]}
}

func parseControl(raw []byte) []control {
	// Keep continuation whitespace, including the Debian dot for a blank description line.
	var result []control
	current := control{}
	var field string
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case line == "":
			if len(current) > 0 {
				result = append(result, current)
				current = control{}
			}
			field = ""
		case line[0] == ' ' || line[0] == '\t':
			if field != "" {
				current[field] += "\n" + line
			}
		default:
			key, value, ok := strings.Cut(line, ":")
			field = ""
			if ok && fieldName.MatchString(key) {
				field = strings.ToLower(key)
				current[field] = strings.TrimSpace(value)
			}
		}
	}
	if len(current) > 0 {
		result = append(result, current)
	}
	return result
}

func readDeb(r io.Reader, filename string) (control, error) {
	var magic [8]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil || string(magic[:]) != "!<arch>\n" {
		return nil, domain.InvalidInput("invalid Debian ar archive")
	}
	// The control member precedes the data member in a Debian package.
	for range 32 {
		var header [60]byte
		if _, err := io.ReadFull(r, header[:]); err != nil || string(header[58:]) != "`\n" {
			break
		}
		name := strings.TrimSuffix(strings.TrimSpace(string(header[:16])), "/")
		size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil || size < 0 || strings.HasPrefix(name, "data.tar") {
			break
		}
		switch name {
		case "control.tar", "control.tar.gz", "control.tar.xz", "control.tar.zst":
			if size > maxControlArchiveBytes {
				return nil, domain.InvalidInput("Debian control archive exceeds the 16 MiB member size limit")
			}
			member := &io.LimitedReader{R: r, N: size}
			fields, err := readControlTar(member, name)
			if err != nil {
				return nil, err
			}
			if member.N != 0 {
				return nil, domain.InvalidInput("truncated Debian ar control member")
			}
			return fields, nil
		}
		if size > maxControlArchiveBytes {
			break
		}
		if _, err := io.CopyN(io.Discard, r, size+size%2); err != nil {
			break
		}
	}
	return nil, domain.InvalidInput("missing or invalid Debian control archive")
}

func readControlTar(r io.Reader, name string) (control, error) {
	switch name {
	case "control.tar.gz":
		z, err := gzip.NewReader(r)
		if err != nil {
			return nil, domain.InvalidInput("invalid Debian control gzip")
		}
		defer z.Close()
		r = z
	case "control.tar.xz":
		z, err := (xz.ReaderConfig{DictCap: maxControlArchiveBytes}).NewReader(r)
		if err != nil {
			return nil, domain.InvalidInput("invalid Debian control xz")
		}
		r = z
	case "control.tar.zst":
		z, err := zstd.NewReader(r, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxControlArchiveBytes))
		if err != nil {
			return nil, domain.InvalidInput("invalid Debian control zstd")
		}
		defer z.Close()
		r = z
	}

	bounded := &io.LimitedReader{R: r, N: maxControlArchiveBytes + 1}
	tr := tar.NewReader(bounded)
	for {
		h, err := tr.Next()
		if err != nil {
			if bounded.N == 0 {
				return nil, domain.InvalidInput("Debian control archive exceeds the decompressed size limit")
			}
			break
		}
		if (h.Name != "control" && h.Name != "./control") || h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > maxControlFileBytes {
			return nil, domain.InvalidInput("Debian control file exceeds the size limit")
		}
		raw, err := io.ReadAll(tr)
		if err != nil || bytes.ContainsRune(raw, 0) {
			break
		}
		// Finish the bounded stream even when control is the first entry.
		// This enforces the total limit and checks the compression footer.
		_, err = io.Copy(io.Discard, bounded)
		if bounded.N == 0 {
			return nil, domain.InvalidInput("Debian control archive exceeds the decompressed size limit")
		}
		if err != nil {
			return nil, domain.InvalidInput("invalid Debian control archive")
		}
		stanzas := parseControl(raw)
		if len(stanzas) == 1 && stanzas[0].valid() {
			return stanzas[0], nil
		}
		break
	}
	return nil, domain.InvalidInput("missing or invalid Debian package control fields")
}
