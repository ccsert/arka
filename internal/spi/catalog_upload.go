package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

// ComponentArchiveUploader publishes a single archive using the format's native
// package identity and metadata semantics. RelPath carries its original filename.
type ComponentArchiveUploader interface {
	UploadComponentArchive(context.Context, Runtime, domain.Repository, string, PutAssetRequest) error
}
