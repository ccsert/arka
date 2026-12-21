package spi

import "context"

// MigrationObjectCopy is issued from trusted operator configuration, not a
// source HTTP response. Credentials and endpoints are never carried here.
type MigrationObjectCopy struct {
	Bucket    string
	Key       string
	ETag      string
	VersionID string
	SHA256    string
	Size      int64
}

// VerifiedMigrationBlobCopier is optional. Successful copies are unpublished
// and must already have a recorded write intent for the destination key.
type VerifiedMigrationBlobCopier interface {
	MigrationCopyIdentity() string
	CopyVerifiedMigrationBlob(context.Context, MigrationObjectCopy, string) (BlobDigest, error)
}
