package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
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

func (s *Store) putMultipart(ctx context.Context, key string, f *os.File, totalSize int64) error {
	uploadID, err := s.initiateMultipart(ctx, key)
	if err != nil {
		return err
	}

	partSize := s.partSize
	var parts []completedPart
	partNum := 1
	var offset int64

	for offset < totalSize {
		chunkSize := partSize
		if offset+chunkSize > totalSize {
			chunkSize = totalSize - offset
		}
		etag, err := s.uploadPart(ctx, key, uploadID, partNum, f, offset, chunkSize)
		if err != nil {
			_ = s.abortMultipart(context.Background(), key, uploadID)
			return err
		}
		parts = append(parts, completedPart{PartNumber: partNum, ETag: etag})
		offset += chunkSize
		partNum++
	}

	if err := s.completeMultipart(ctx, key, uploadID, parts); err != nil {
		_ = s.abortMultipart(context.Background(), key, uploadID)
		return err
	}
	return nil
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

func (s *Store) uploadPart(ctx context.Context, key, uploadID string, partNum int, f *os.File, offset, size int64) (string, error) {
	// Compute exact part SHA-256 first using SectionReader so SigV4 verifies chunk integrity without RAM buffering.
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, offset, size)); err != nil {
		return "", err
	}
	partHash := hex.EncodeToString(h.Sum(nil))

	u := s.objectURL(key)
	q := url.Values{}
	q.Set("partNumber", strconv.Itoa(partNum))
	q.Set("uploadId", uploadID)
	u.RawQuery = q.Encode()

	bodyReader := io.NewSectionReader(f, offset, size)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bodyReader)
	if err != nil {
		return "", err
	}
	req.ContentLength = size
	s.signV4(req, partHash)

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("s3 upload part %d failed (%d): %s", partNum, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	etag := strings.TrimSpace(resp.Header.Get("ETag"))
	if etag == "" {
		return "", fmt.Errorf("s3 upload part %d missing ETag header", partNum)
	}
	return etag, nil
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
	return nil
}
