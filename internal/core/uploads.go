package core

import (
	"context"
	"crypto/sha256"
	"encoding"
	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"io"
	"log/slog"
	"time"
)

type uploadStore interface {
	CreateUpload(context.Context, domain.Repository, string) (domain.UploadSession, error)
	ReadUpload(context.Context, domain.UploadID) (domain.UploadSession, error)
	MutateUpload(context.Context, domain.UploadID, func(*domain.UploadSession) error) error
	PendingUploadCleanup(context.Context) ([]domain.UploadSession, error)
	CleanUpload(context.Context, domain.UploadID, func(domain.UploadSession) error) error
}

func (k *Kernel) uploadStore() (uploadStore, error) {
	s, ok := k.store.(uploadStore)
	if !ok {
		return nil, domain.InvalidState("upload session storage unavailable")
	}
	return s, nil
}
func (k *Kernel) stagingFor(ctx context.Context, id domain.PoolID) (spi.StagingStore, error) {
	backend, err := k.blobStoreForPool(ctx, id)
	if err != nil {
		return nil, err
	}
	stage, ok := backend.(spi.StagingStore)
	if !ok {
		return nil, domain.InvalidState("pool does not support shared staging")
	}
	return stage, nil
}
func (k *Kernel) StartUpload(ctx context.Context, r domain.Repository, target string) (domain.UploadSession, error) {
	if err := r.CheckWrite(); err != nil {
		return domain.UploadSession{}, err
	}
	s, err := k.uploadStore()
	if err != nil {
		return domain.UploadSession{}, err
	}
	if _, err = k.stagingFor(ctx, r.PoolID); err != nil {
		return domain.UploadSession{}, err
	}
	return s.CreateUpload(ctx, r, target)
}
func checkUpload(u domain.UploadSession, r domain.Repository, target string) error {
	if u.RepoID != r.ID || u.PoolID != r.PoolID || u.Target != target {
		return domain.NotFound("upload session not found")
	}
	return nil
}
func (k *Kernel) InspectUpload(ctx context.Context, r domain.Repository, target string, id domain.UploadID) (domain.UploadSession, error) {
	s, err := k.uploadStore()
	if err != nil {
		return domain.UploadSession{}, err
	}
	u, err := s.ReadUpload(ctx, id)
	if err != nil {
		return domain.UploadSession{}, err
	}
	return u, checkUpload(u, r, target)
}
func (k *Kernel) WriteUpload(ctx context.Context, r domain.Repository, target string, id domain.UploadID, offset, length int64, body io.Reader, path, digest string) (out domain.UploadSession, err error) {
	s, err := k.uploadStore()
	if err != nil {
		return out, err
	}
	// Resolve the shared backend before acquiring a session lock. A cold pool
	// lookup can need a separate database connection.
	stage, err := k.stagingFor(ctx, r.PoolID)
	if err != nil {
		return out, err
	}
	if digest != "" {
		out, err := k.finalizeUpload(ctx, s, stage, r, target, id, offset, length, body, path, digest)
		if err == nil {
			k.tryCleanUpload(ctx, s, out)
		}
		return out, err
	}
	err = s.MutateUpload(ctx, id, func(u *domain.UploadSession) error {
		if err := checkWritableUpload(*u, r, target, offset); err != nil {
			return err
		}
		if err := appendUpload(ctx, stage, u, body, length); err != nil {
			return err
		}
		out = *u
		return nil
	})
	return out, err
}

func checkWritableUpload(u domain.UploadSession, r domain.Repository, target string, offset int64) error {
	if err := checkUpload(u, r, target); err != nil {
		return err
	}
	if u.Cancelled {
		return domain.NotFound("upload session cancelled")
	}
	if u.Digest != "" {
		return domain.Conflict("upload already completed")
	}
	if u.Offset != offset {
		return domain.Conflict("upload offset mismatch")
	}
	return nil
}

func (k *Kernel) finalizeUpload(ctx context.Context, s uploadStore, stage spi.StagingStore, r domain.Repository, target string, id domain.UploadID, offset, length int64, body io.Reader, path, digest string) (out domain.UploadSession, err error) {
	snapshot, err := s.ReadUpload(ctx, id)
	if err != nil {
		return out, err
	}
	if snapshot.Digest == digest && checkUpload(snapshot, r, target) == nil {
		return snapshot, nil
	}
	if err := checkWritableUpload(snapshot, r, target, offset); err != nil {
		return out, err
	}

	// The final request body can stream straight into the verified blob. Only
	// immutable, committed part keys are read, so a failed attempt leaves the
	// upload offset intact and creates no extra staging keys.
	parts := &uploadReader{ctx: ctx, stage: stage, id: id, parts: snapshot.Parts}
	defer parts.Close()
	tail := &uploadTail{body: body, expected: length}
	req := spi.PutAssetRequest{
		Repository: r, RelPath: path, ContentType: "application/octet-stream", ExpectedSHA256: digest,
		Body: spi.VerifiedUploadBody(io.MultiReader(parts, tail), digest),
	}
	blob, err := k.preparePublicationAsset(ctx, req)
	if err != nil {
		// A concurrent completion can clear the staged parts while they are read.
		if current, readErr := s.ReadUpload(ctx, id); readErr == nil && current.Digest == digest && checkUpload(current, r, target) == nil {
			return current, nil
		}
		return out, err
	}
	err = k.runPublication(ctx, r.ID, true, func(ctx context.Context) error {
		return s.MutateUpload(ctx, id, func(u *domain.UploadSession) error {
			if u.Digest == digest && checkUpload(*u, r, target) == nil {
				out = *u
				return nil
			}
			if err := checkWritableUpload(*u, r, target, snapshot.Offset); err != nil {
				return err
			}
			if _, err := k.recordAsset(ctx, req, blob, false); err != nil {
				return err
			}
			u.Offset += tail.read
			u.Digest = digest
			out = *u
			return nil
		})
	})
	return out, err
}

type uploadTail struct {
	body     io.Reader
	expected int64
	read     int64
}

func (r *uploadTail) Read(p []byte) (n int, err error) {
	err = io.EOF
	if r.body != nil {
		n, err = r.body.Read(p)
		r.read += int64(n)
	}
	if r.expected >= 0 && (r.read > r.expected || err == io.EOF && r.read != r.expected) {
		return n, domain.InvalidInput("upload length disagrees with content range")
	}
	return n, err
}

func appendUpload(ctx context.Context, stage spi.StagingStore, u *domain.UploadSession, body io.Reader, length int64) error {
	h := sha256.New()
	if len(u.HashState) > 0 {
		if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(u.HashState); err != nil {
			return err
		}
	}
	start := u.Offset
	if body != nil {
		buf := make([]byte, 4<<20)
		for {
			n, err := io.ReadFull(body, buf)
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return err
			}
			if n > 0 {
				if len(u.Parts) >= 100000 {
					return domain.InvalidInput("upload has too many parts")
				}
				part := domain.NewUploadID()
				if e := stage.WritePart(ctx, u.ID, part, buf[:n]); e != nil {
					return domain.StorageError("write staged upload part", e)
				}
				h.Write(buf[:n])
				u.Parts = append(u.Parts, part)
				u.Offset += int64(n)
			}
			if err != nil {
				break
			}
		}
	}
	if length >= 0 && u.Offset-start != length {
		return domain.InvalidInput("upload length disagrees with content range")
	}
	var err error
	u.HashState, err = h.(encoding.BinaryMarshaler).MarshalBinary()
	return err
}

type uploadReader struct {
	ctx    context.Context
	stage  spi.StagingStore
	id     domain.UploadID
	parts  []domain.UploadID
	reader io.ReadCloser
}

func (r *uploadReader) Close() error {
	if r.reader != nil {
		return r.reader.Close()
	}
	return nil
}
func (r *uploadReader) Read(b []byte) (int, error) {
	for {
		if r.reader == nil {
			if len(r.parts) == 0 {
				return 0, io.EOF
			}
			var err error
			r.reader, err = r.stage.OpenPart(r.ctx, r.id, r.parts[0])
			if err != nil {
				return 0, err
			}
			r.parts = r.parts[1:]
		}
		n, err := r.reader.Read(b)
		if err != io.EOF {
			return n, err
		}
		if err = r.reader.Close(); err != nil {
			return n, err
		}
		r.reader = nil
		if n > 0 {
			return n, nil
		}
	}
}
func (k *Kernel) CancelUpload(ctx context.Context, r domain.Repository, target string, id domain.UploadID) error {
	s, err := k.uploadStore()
	if err != nil {
		return err
	}
	var cancelled domain.UploadSession
	err = s.MutateUpload(ctx, id, func(u *domain.UploadSession) error {
		if err := checkUpload(*u, r, target); err != nil {
			return err
		}
		if u.Digest != "" {
			return domain.Conflict("upload already completed")
		}
		u.Cancelled = true
		cancelled = *u
		return nil
	})
	if err == nil {
		k.tryCleanUpload(ctx, s, cancelled)
	}
	return err
}
func (k *Kernel) tryCleanUpload(ctx context.Context, s uploadStore, u domain.UploadSession) {
	cleanupCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stageCtx, stageCancel := context.WithTimeout(cleanupCtx, 45*time.Second)
	stage, stageErr := k.stagingFor(stageCtx, u.PoolID)
	stageCancel()
	recordCtx := cleanupCtx
	if stageErr != nil && ctx.Err() == nil && cleanupCtx.Err() != nil {
		// Preserve a bounded DB window to advance retry ordering when pool init timed out.
		var recordCancel context.CancelFunc
		recordCtx, recordCancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer recordCancel()
	}
	err := s.CleanUpload(recordCtx, u.ID, func(current domain.UploadSession) error {
		if stageErr != nil {
			return stageErr
		}
		return stage.ClearParts(cleanupCtx, current.ID)
	})
	if err != nil && ctx.Err() == nil {
		slog.Warn("upload staging cleanup will retry", "upload", u.ID.String())
	}
}
func (k *Kernel) cleanAbandonedUploads() {
	s, _ := k.uploadStore()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-k.bgCtx.Done():
			return
		case <-ticker.C:
			sessions, err := s.PendingUploadCleanup(k.bgCtx)
			if err != nil {
				continue
			}
			for _, session := range sessions {
				k.tryCleanUpload(k.bgCtx, s, session)
			}
		}
	}
}
