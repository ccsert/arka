package spi

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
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
