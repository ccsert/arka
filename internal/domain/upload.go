package domain

import (
	"database/sql/driver"
	"github.com/google/uuid"
	"time"
)

type UploadID struct{ uuid.UUID }

func NewUploadID() UploadID                      { return UploadID{uuid.New()} }
func ParseUploadID(s string) (UploadID, error)   { id, err := uuid.Parse(s); return UploadID{id}, err }
func (id *UploadID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id UploadID) Value() (driver.Value, error) { return id.String(), nil }

type UploadSession struct {
	ID                 UploadID
	RepoID             RepoID
	PoolID             PoolID
	Target             string
	Offset             int64
	Parts              []UploadID
	HashState          []byte
	Digest             string
	Cancelled, Cleaned bool
	ExpiresAt          time.Time
}
