package spi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"github.com/ccsert/arka/internal/domain"
	"hash"
	"io"
)

// StagingStore stores private parts in a namespace separate from published blobs.
// The session ID and part ID are server generated.
type StagingStore interface {
	WritePart(context.Context, domain.UploadID, domain.UploadID, []byte) error
	OpenPart(context.Context, domain.UploadID, domain.UploadID) (io.ReadCloser, error)
	ClearParts(context.Context, domain.UploadID) error
}
type UploadRuntime interface {
	StartUpload(context.Context, domain.Repository, string) (domain.UploadSession, error)
	InspectUpload(context.Context, domain.Repository, string, domain.UploadID) (domain.UploadSession, error)
	WriteUpload(context.Context, domain.Repository, string, domain.UploadID, int64, int64, io.Reader, string, string) (domain.UploadSession, error)
	CancelUpload(context.Context, domain.Repository, string, domain.UploadID) error
}

// VerifiedUploadBody returns a checksum error on the final read so the blob
// store discards incomplete or mismatching bytes before publishing its object.
func VerifiedUploadBody(body io.Reader, digest string) io.Reader {
	return &verifiedUploadReader{body: body, sha: sha256.New(), expected: digest}
}

type verifiedUploadReader struct {
	body     io.Reader
	sha      hash.Hash
	expected string
}

func (v *verifiedUploadReader) Read(buf []byte) (int, error) {
	n, err := v.body.Read(buf)
	v.sha.Write(buf[:n])
	if err == io.EOF && hex.EncodeToString(v.sha.Sum(nil)) != v.expected {
		return n, domain.ChecksumMismatch("upload digest mismatch")
	}
	return n, err
}
