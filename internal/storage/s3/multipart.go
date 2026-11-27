package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type initiateMultipartResult struct {
	XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
	UploadID string   `xml:"UploadId"`
}

type completeMultipartRequest struct {
	XMLName xml.Name        `xml:"CompleteMultipartUpload"`
	Parts   []completedPart `xml:"Part"`
}

type completedPart struct {
	PartNumber int    `xml:"PartNumber"`
	ETag       string `xml:"ETag"`
}

// Part bodies stream from the spool, so transport buffers (not partSize) determine
// in-flight memory. All storage pools share the process limit.
var globalPartSlots = make(chan struct{}, 32)

type spoolPart struct {
	offset, size int64
	digest       [sha256.Size]byte
}

// partHasher consumes the same slices written to the spool. Keeping it on
// the writer side preserves Reader.WriteTo for small in-memory inputs.
type partHasher struct {
	ctx                              context.Context
	size, threshold, offset, pending int64
	h                                hash.Hash
	parts                            []spoolPart
}

func spoolParts(ctx context.Context, dst io.Writer, src io.Reader, size, threshold int64) ([]spoolPart, int64, error) {
	parts := partHasher{ctx: ctx, h: sha256.New(), size: size, threshold: threshold}
	n, err := io.Copy(io.MultiWriter(dst, &parts), src)
	if err == nil && parts.pending > 0 {
		err = parts.finish()
	}
	return parts.parts, n, err
}

func (p *partHasher) Write(b []byte) (int, error) {
	total := len(b)
	for len(b) > 0 {
		if err := p.ctx.Err(); err != nil {
			return total - len(b), err
		}
		n := min(int64(len(b)), p.size-p.pending)
		p.h.Write(b[:n])
		b = b[n:]
		p.pending += n
		if p.pending == p.size {
			if err := p.finish(); err != nil {
				return total - len(b), err
			}
		}
	}
	return total, nil
}

func (p *partHasher) finish() error {
	// Single PUTs below a custom threshold may exceed this number of tiny
	// test-sized parts. Only multipart uploads need the descriptors.
	if len(p.parts) < 10000 {
		part := spoolPart{offset: p.offset, size: p.pending}
		p.h.Sum(part.digest[:0])
		p.parts = append(p.parts, part)
	} else if p.offset+p.pending >= p.threshold {
		return fmt.Errorf("s3 multipart exceeds 10000 parts")
	}
	p.offset += p.pending
	p.pending = 0
	p.h.Reset()
	return nil
}

func (s *Store) putMultipart(ctx context.Context, key string, f io.ReaderAt, chunks []spoolPart) (err error) {
	uploadID, err := s.initiateMultipart(ctx, key)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			err = errors.Join(err, s.abortMultipart(cleanup, key, uploadID))
		}
	}()
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	completed := make([]completedPart, len(chunks))
	var wg sync.WaitGroup
launch:
	for i, part := range chunks {
		select {
		case s.partSlots <- struct{}{}:
		case <-work.Done():
			break launch
		}
		wg.Go(func() {
			defer func() { <-s.partSlots }()
			select {
			case globalPartSlots <- struct{}{}:
			case <-work.Done():
				return
			}
			defer func() { <-globalPartSlots }()
			etag, err := s.uploadPart(work, key, uploadID, i+1, f, part)
			if err != nil {
				cancel(err)
				return
			}
			completed[i] = completedPart{PartNumber: i + 1, ETag: etag}
		})
	}
	wg.Wait()
	if err := context.Cause(work); err != nil {
		return err
	}
	return s.completeMultipart(ctx, key, uploadID, completed)
}

func (s *Store) initiateMultipart(ctx context.Context, key string) (string, error) {
	u := s.objectURL(key)
	u.RawQuery = "uploads="

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), nil)
	if err != nil {
		return "", err
	}
	s.signV4(req, emptySHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("s3 initiate multipart failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed initiateMultipartResult
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("parse initiate multipart response: %w", err)
	}
	if parsed.UploadID == "" {
		return "", fmt.Errorf("s3 initiate multipart returned empty uploadId")
	}
	return parsed.UploadID, nil
}

func (s *Store) uploadPart(ctx context.Context, key, uploadID string, partNum int, f io.ReaderAt, part spoolPart) (string, error) {
	// UploadPart is idempotent for a given upload ID and part number.
	for attempt := 0; ; attempt++ {
		etag, retry, err := s.sendPart(ctx, key, uploadID, partNum, f, part)
		if err == nil || !retry || attempt == 2 {
			return etag, err
		}
		timer := time.NewTimer((100 * time.Millisecond) << attempt)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}

func (s *Store) sendPart(ctx context.Context, key, uploadID string, partNum int, f io.ReaderAt, part spoolPart) (string, bool, error) {
	u := s.objectURL(key)
	q := url.Values{}
	q.Set("partNumber", strconv.Itoa(partNum))
	q.Set("uploadId", uploadID)
	u.RawQuery = q.Encode()

	bodyReader := io.NewSectionReader(f, part.offset, part.size)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bodyReader)
	if err != nil {
		return "", false, err
	}
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(io.NewSectionReader(f, part.offset, part.size)), nil
	}
	req.ContentLength = part.size
	s.signV4(req, hex.EncodeToString(part.digest[:]))

	resp, err := s.client.Do(req)
	if err != nil {
		var network net.Error
		return "", ctx.Err() == nil && (errors.As(err, &network) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)), err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		retry := resp.StatusCode == 429 || resp.StatusCode == 500 || resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504
		return "", retry, fmt.Errorf("s3 upload part %d failed (%d): %s", partNum, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if got := resp.Header.Get("X-Amz-Checksum-Sha256"); got != "" && got != base64.StdEncoding.EncodeToString(part.digest[:]) {
		return "", false, fmt.Errorf("s3 part %d checksum mismatch", partNum)
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	if etag == "" {
		return "", false, fmt.Errorf("s3 upload part %d missing ETag header", partNum)
	}
	return etag, false, nil
}

func (s *Store) completeMultipart(ctx context.Context, key, uploadID string, parts []completedPart) error {
	payload, err := xml.Marshal(completeMultipartRequest{Parts: parts})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	payloadHash := hex.EncodeToString(sum[:])

	u := s.objectURL(key)
	q := url.Values{}
	q.Set("uploadId", uploadID)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", "application/xml")
	s.signV4(req, payloadHash)

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("s3 complete multipart failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var reply struct {
		XMLName xml.Name
		Code    string
		Message string
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply); err != nil && err != io.EOF {
		return err
	}
	if reply.XMLName.Local == "Error" {
		return fmt.Errorf("s3 complete multipart: %s: %s", reply.Code, reply.Message)
	}
	return nil
}

func (s *Store) abortMultipart(ctx context.Context, key, uploadID string) error {
	u := s.objectURL(key)
	q := url.Values{}
	q.Set("uploadId", uploadID)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	s.signV4(req, emptySHA256)

	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("s3 abort multipart failed (%d)", resp.StatusCode)
	}
	return nil
}
