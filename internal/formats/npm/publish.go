// The attachment body can precede its version manifest and checksums. Decode it
// into a single request-owned spool and publish only after the whole JSON is valid.
package npm

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type publishPayload struct {
	file   *os.File
	offset int64
}

func (p *publishPayload) close() {
	if p.file != nil {
		p.file.Close()
		os.Remove(p.file.Name())
	}
}

type attachment struct {
	offset, size                              int64
	contentType                               string
	digests                                   tarballDigests
	expectedSHA256, expectedSHA1, expectedMD5 string
}
type tarballDigests struct{ sha1Hex, sha1Base64, sha256Base64, sriSHA512 string }

func (s tarballDigests) verifySRI(value string) error {
	for _, token := range strings.Fields(value) {
		algo, encoded, ok := strings.Cut(token, "-")
		if !ok {
			continue
		}
		var got string
		switch strings.ToLower(algo) {
		case "sha1":
			got = s.sha1Base64
		case "sha256":
			got = s.sha256Base64
		case "sha512":
			got = strings.TrimPrefix(s.sriSHA512, "sha512-")
		default:
			continue
		}
		if got == encoded {
			return nil
		}
		return domain.ChecksumMismatch(fmt.Sprintf("integrity %s mismatch", algo))
	}
	return nil
}

func (p *publishPayload) parse(src io.Reader) (map[string]json.RawMessage, map[string]attachment, error) {
	r := publishJSON{bufio.NewReader(src)}
	doc := make(map[string]json.RawMessage)
	var atts map[string]attachment
	if r.peek() != '{' {
		return nil, nil, fmt.Errorf("expected npm publish JSON object")
	}
	err := r.object(func(key string) error {
		if key != "_attachments" {
			v, err := r.value()
			doc[key] = v
			return err
		}
		atts = make(map[string]attachment)
		return r.object(func(name string) error {
			var a attachment
			var length *int64
			var haveData bool
			err := r.object(func(field string) error {
				if strings.EqualFold(field, "data") {
					var src io.Reader = strings.NewReader("")
					if r.peek() == '"' {
						r.ReadByte()
						src = &base64String{r: r.Reader}
					} else if err := r.null(); err != nil {
						return err
					}
					haveData = true
					return p.spool(&a, base64.NewDecoder(base64.StdEncoding, src))
				}
				v, err := r.value()
				if err != nil {
					return err
				}
				switch strings.ToLower(field) {
				case "content_type":
					return json.Unmarshal(v, &a.contentType)
				case "length":
					return json.Unmarshal(v, &length)
				}
				return nil
			})
			if err != nil {
				return fmt.Errorf("invalid attachment %q: %w", name, err)
			}
			if !haveData {
				if err := p.spool(&a, strings.NewReader("")); err != nil {
					return err
				}
			}
			if length != nil && *length != a.size {
				return fmt.Errorf("attachment %q length mismatch", name)
			}
			atts[name] = a
			return nil
		})
	})
	if err == nil {
		_, err = r.nonSpace()
		if err == io.EOF {
			err = nil
		} else if err == nil {
			err = fmt.Errorf("trailing JSON data")
		}
	}
	return doc, atts, err
}
func (p *publishPayload) spool(a *attachment, src io.Reader) error {
	if p.file == nil {
		var err error
		p.file, err = os.CreateTemp("", "arka-npm-*")
		if err != nil {
			return err
		}
	}
	h1, h256, h512 := sha1.New(), sha256.New(), sha512.New()
	out := bufio.NewWriterSize(p.file, 64<<10)
	n, err := io.Copy(io.MultiWriter(out, h1, h256, h512), src)
	if err != nil {
		return fmt.Errorf("read attachment data: %w", err)
	}
	if err := out.Flush(); err != nil {
		return err
	}
	a.offset, a.size = p.offset, n
	p.offset += n
	b64 := base64.StdEncoding.EncodeToString
	a.digests = tarballDigests{hex.EncodeToString(h1.Sum(nil)), b64(h1.Sum(nil)), b64(h256.Sum(nil)), "sha512-" + b64(h512.Sum(nil))}
	return nil
}

type publishJSON struct{ *bufio.Reader }

func (r publishJSON) nonSpace() (byte, error) {
	for {
		b, err := r.Peek(1)
		if err != nil {
			return 0, err
		}
		switch b[0] {
		case ' ', '\r', '\n', '\t':
			r.Discard(1)
		default:
			return b[0], nil
		}
	}
}
func (r publishJSON) peek() byte { b, _ := r.nonSpace(); return b }
func (r publishJSON) take(want byte) error {
	if r.peek() != want {
		return fmt.Errorf("expected %q in publish JSON", want)
	}
	_, err := r.ReadByte()
	return err
}
func (r publishJSON) null() error {
	v, err := r.value()
	if err != nil {
		return err
	}
	if string(v) != "null" {
		return fmt.Errorf("expected JSON null")
	}
	return nil
}
func (r publishJSON) object(field func(string) error) error {
	if r.peek() == 'n' {
		return r.null()
	}
	if err := r.take('{'); err != nil {
		return err
	}
	if r.peek() == '}' {
		return r.take('}')
	}
	for {
		if r.peek() != '"' {
			return fmt.Errorf("expected JSON property")
		}
		raw, err := r.value()
		if err != nil {
			return err
		}
		var key string
		if err = json.Unmarshal(raw, &key); err != nil {
			return err
		}
		if err = r.take(':'); err != nil {
			return err
		}
		if err = field(key); err != nil {
			return err
		}
		if r.peek() == '}' {
			return r.take('}')
		}
		if err = r.take(','); err != nil {
			return err
		}
	}
}

// value reads one ordinary metadata value. Its boundaries are lexical; the
// standard JSON validator checks escapes, nesting, numbers and object syntax.
func (r publishJSON) value() (json.RawMessage, error) {
	first, err := r.nonSpace()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	depth := 0
	inString, escaped := false, false
	for {
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		buf.WriteByte(b)
		if inString {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				inString = false
			}
		} else {
			switch b {
			case '"':
				inString = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		if depth <= 0 && !inString {
			if first == '"' || first == '{' || first == '[' {
				break
			}
			next, err := r.Peek(1)
			if err != nil || bytes.ContainsRune([]byte(",}] \r\n\t"), rune(next[0])) {
				break
			}
		}
	}
	if !json.Valid(buf.Bytes()) {
		return nil, fmt.Errorf("invalid npm publish JSON value")
	}
	return buf.Bytes(), nil
}

// base64String exposes the unescaped characters of a JSON string to the
// standard base64 decoder. Only ASCII characters can belong to a base64 value.
type base64String struct {
	r            *bufio.Reader
	done, padded bool
}

func (s *base64String) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if s.done {
		return 0, io.EOF
	}
	if _, err := s.r.Peek(1); err != nil {
		return 0, io.ErrUnexpectedEOF
	}
	buf, _ := s.r.Peek(min(len(dst), s.r.Buffered()))
	i := bytes.IndexAny(buf, "\"\\\r\n")
	if i < 0 {
		i = len(buf)
	}
	if i > 0 {
		copy(dst, buf[:i])
		s.r.Discard(i)
		return s.check(dst[:i])
	}
	c, _ := s.r.ReadByte()
	switch c {
	case '"':
		s.done = true
		return 0, io.EOF
	case '\\':
		c, err := s.r.ReadByte()
		if err != nil {
			return 0, err
		}
		switch c {
		case '/':
			dst[0] = '/'
		case 'r':
			dst[0] = '\r'
		case 'n':
			dst[0] = '\n'
		case 'u':
			var digits [4]byte
			if _, err := io.ReadFull(s.r, digits[:]); err != nil {
				return 0, err
			}
			v, err := strconv.ParseUint(string(digits[:]), 16, 7)
			if err != nil {
				return 0, fmt.Errorf("invalid base64 unicode escape")
			}
			dst[0] = byte(v)
		default:
			return 0, fmt.Errorf("invalid escaped base64 character")
		}
		return s.check(dst[:1])
	default:
		return 0, fmt.Errorf("invalid newline in JSON string")
	}
}

func (s *base64String) check(b []byte) (int, error) {
	if !s.padded {
		i := bytes.IndexByte(b, '=')
		if i < 0 {
			return len(b), nil
		}
		s.padded = true
		if len(bytes.Trim(b[i:], "=\r\n")) == 0 {
			return len(b), nil
		}
	} else if len(bytes.Trim(b, "=\r\n")) == 0 {
		return len(b), nil
	}
	return 0, fmt.Errorf("invalid base64 data after padding")
}

func (d *Driver) publish(ctx context.Context, req spi.ProtocolRequest, pkg, scope, pkgName string, rt spi.Runtime, incoming map[string]json.RawMessage, attachments map[string]attachment, source *os.File) error {
	incomingVersions, incomingTags, err := validatePublishMetadata(incoming)
	if err != nil {
		return err
	}
	packumentPath := pkg + "/packument.json"
	return spi.WithRepositoryAssetLock(ctx, rt, req.Repository, packumentPath, func(ctx context.Context) error {
		existing, err := d.loadStoredPackument(ctx, req.Repository, pkg, rt)
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return err
		}

		if len(incomingTags) != 0 {
			storedVersions, _ := readPackumentMap[json.RawMessage](existing["versions"])
			for _, target := range incomingTags {
				if incomingVersions[target] == nil && !isPackumentVersion(storedVersions[target]) {
					return domain.InvalidInput(fmt.Sprintf("version %q does not exist for package %q", target, pkg))
				}
			}
		}

		// Map tarball filename -> version metadata so we can verify shasum/integrity and pick accurate coordinates.
		versionByFile := make(map[string]string)
		for ver, vObj := range incomingVersions {
			expectedFile := defaultTarballFilename(pkgName, ver)
			versionByFile[expectedFile] = ver
			if distMap, ok := parseDistMap(vObj); ok {
				if rawTB, ok := distMap["tarball"]; ok {
					var tbURL string
					if json.Unmarshal(rawTB, &tbURL) == nil && tbURL != "" {
						if base := remoteFilename(tbURL); base != "" {
							versionByFile[base] = ver
						}
					}
				}
			}
		}

		// Track stored attachment filenames by version so we rewrite versions[v].dist.tarball accurately.
		storedFileByVersion := make(map[string]string)
		storedDigestByVersion := make(map[string]tarballDigests)

		for attKey, att := range attachments {
			tarballFilename := path.Base(strings.ReplaceAll(attKey, "\\", "/"))
			if tarballFilename == "" || tarballFilename == "." || tarballFilename == ".." {
				return domain.InvalidInput(fmt.Sprintf("invalid attachment filename %q", attKey))
			}

			ver := versionByFile[tarballFilename]
			if ver == "" {
				ver = extractVersionFromTarball(pkgName, tarballFilename)
			}

			// Verify shasum/integrity if present on the matching version manifest.
			var expectedSHA1 string
			if vObj, ok := incomingVersions[ver]; ok {
				if distMap, ok := parseDistMap(vObj); ok {
					if rawSum, ok := distMap["shasum"]; ok {
						var shasum string
						if json.Unmarshal(rawSum, &shasum) == nil && shasum != "" {
							expectedSHA1 = strings.TrimSpace(shasum)
						}
					}
					if rawInt, ok := distMap["integrity"]; ok {
						var integrity string
						if json.Unmarshal(rawInt, &integrity) == nil && integrity != "" {
							if err := att.digests.verifySRI(integrity); err != nil {
								return err
							}
						}
					}
				}
			}

			digests := att.digests
			if expectedSHA1 != "" && !strings.EqualFold(expectedSHA1, digests.sha1Hex) {
				return domain.ChecksumMismatch(fmt.Sprintf("shasum mismatch for %s: expected %s, got %s", tarballFilename, expectedSHA1, digests.sha1Hex))
			}

			if att.expectedSHA1 != "" {
				expectedSHA1 = att.expectedSHA1
			}
			ct := att.contentType
			if ct == "" {
				ct = "application/gzip"
			}
			relTarballPath := fmt.Sprintf("%s/-/%s", pkg, tarballFilename)
			_, err := rt.PutAsset(ctx, spi.PutAssetRequest{
				Repository:     req.Repository,
				RelPath:        relTarballPath,
				ContentType:    ct,
				Body:           io.NewSectionReader(source, att.offset, att.size),
				Coordinate:     publishCoordinate(scope, pkgName, ver, incomingVersions[ver], incoming),
				ExpectedSHA256: att.expectedSHA256,
				ExpectedSHA1:   expectedSHA1,
				ExpectedMD5:    att.expectedMD5,
			})
			if err != nil {
				return err
			}

			if ver != "" {
				storedFileByVersion[ver] = tarballFilename
				storedDigestByVersion[ver] = digests
			}
		}

		// Rewrite versions[v].dist.tarball (and populate shasum/integrity if missing).
		for ver, vObj := range incomingVersions {
			tarballFilename := storedFileByVersion[ver]
			if tarballFilename == "" {
				tarballFilename = resolveTarballFilename(pkgName, ver, vObj)
			}
			distMap, _ := parseDistMap(vObj)
			if distMap == nil {
				distMap = make(map[string]json.RawMessage)
			}
			tbURL := buildTarballURL(req.BaseURL, req.Repository.Name, pkg, tarballFilename)
			distMap["tarball"] = mustMarshalRaw(tbURL)
			if dig, ok := storedDigestByVersion[ver]; ok {
				if _, exists := distMap["shasum"]; !exists {
					distMap["shasum"] = mustMarshalRaw(dig.sha1Hex)
				}
				if _, exists := distMap["integrity"]; !exists {
					distMap["integrity"] = mustMarshalRaw(dig.sriSHA512)
				}
			}
			vObj["dist"] = mustMarshalRaw(distMap)
			incomingVersions[ver] = vObj
		}

		// Strip _attachments from persisted packument.
		delete(incoming, "_attachments")
		incoming["_id"] = mustMarshalRaw(pkg)
		incoming["name"] = mustMarshalRaw(pkg)
		incoming["versions"] = mustMarshalRaw(incomingVersions)

		merged := incoming
		if existing != nil {
			merged = mergePackuments(existing, incoming, true)
		}

		nowISO := time.Now().UTC().Format(time.RFC3339Nano)
		timeMap, err := readPackumentMap[string](merged["time"])
		if err != nil {
			return domain.InvalidInput("invalid packument time metadata")
		}
		if _, ok := timeMap["created"]; !ok {
			timeMap["created"] = nowISO
		}
		timeMap["modified"] = nowISO
		for ver := range incomingVersions {
			if _, ok := timeMap[ver]; !ok {
				timeMap[ver] = nowISO
			}
		}
		merged["time"] = mustMarshalRaw(timeMap)

		packumentBytes, err := encodeStoredPackument(merged)
		if err != nil {
			return err
		}

		_, err = rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:  req.Repository,
			RelPath:     packumentPath,
			ContentType: "application/json",
			Body:        bytes.NewReader(packumentBytes),
		})
		if err != nil {
			return err
		}

		return nil
	})
}

// All metadata that affects the merge must be valid before any attachment is written.
func validatePublishMetadata(doc map[string]json.RawMessage) (map[string]map[string]json.RawMessage, map[string]string, error) {
	versions, err := readPackumentMap[map[string]json.RawMessage](doc["versions"])
	if err != nil || bytes.Equal(bytes.TrimSpace(doc["versions"]), []byte("null")) {
		return nil, nil, domain.InvalidInput("invalid versions payload")
	}
	for version, manifest := range versions {
		if version == "" || manifest == nil {
			return nil, nil, domain.InvalidInput("invalid version manifest")
		}
	}
	var tags map[string]string
	if raw, supplied := doc["dist-tags"]; supplied {
		if err := json.Unmarshal(raw, &tags); err != nil || tags == nil {
			return nil, nil, domain.InvalidInput("invalid dist-tags payload")
		}
		for _, target := range tags {
			if strings.TrimSpace(target) == "" {
				return nil, nil, domain.InvalidInput("dist-tag targets must be non-empty strings")
			}
		}
	}
	if _, err := readPackumentMap[string](doc["time"]); err != nil {
		return nil, nil, domain.InvalidInput("invalid packument time metadata")
	}
	return versions, tags, nil
}
