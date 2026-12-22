package domain

import (
	"database/sql/driver"
	"fmt"

	"github.com/google/uuid"
)

// Strong typed UUID wrappers prevent accidentally mixing entity IDs at compile time.

type UserID struct{ uuid.UUID }
type TokenID struct{ uuid.UUID }
type PoolID struct{ uuid.UUID }
type RepoID struct{ uuid.UUID }
type BlobID struct{ uuid.UUID }
type ArtifactID struct{ uuid.UUID }
type AssetID struct{ uuid.UUID }
type GrantID struct{ uuid.UUID }
type AuditEventID struct{ uuid.UUID }
type MigrationSourceID struct{ uuid.UUID }
type MigrationJobID struct{ uuid.UUID }

func NewUserID() UserID                       { return UserID{uuid.New()} }
func NewTokenID() TokenID                     { return TokenID{uuid.New()} }
func NewPoolID() PoolID                       { return PoolID{uuid.New()} }
func NewRepoID() RepoID                       { return RepoID{uuid.New()} }
func NewBlobID() BlobID                       { return BlobID{uuid.New()} }
func NewArtifactID() ArtifactID               { return ArtifactID{uuid.New()} }
func NewAssetID() AssetID                     { return AssetID{uuid.New()} }
func NewGrantID() GrantID                     { return GrantID{uuid.New()} }
func NewAuditEventID() AuditEventID           { return AuditEventID{uuid.New()} }
func NewMigrationSourceID() MigrationSourceID { return MigrationSourceID{uuid.New()} }
func NewMigrationJobID() MigrationJobID       { return MigrationJobID{uuid.New()} }

func ParseUserID(s string) (UserID, error) {
	id, err := uuid.Parse(s)
	return UserID{id}, err
}
func ParseTokenID(s string) (TokenID, error) {
	id, err := uuid.Parse(s)
	return TokenID{id}, err
}
func ParsePoolID(s string) (PoolID, error) {
	id, err := uuid.Parse(s)
	return PoolID{id}, err
}
func ParseRepoID(s string) (RepoID, error) {
	id, err := uuid.Parse(s)
	return RepoID{id}, err
}
func ParseBlobID(s string) (BlobID, error) {
	id, err := uuid.Parse(s)
	return BlobID{id}, err
}
func ParseArtifactID(s string) (ArtifactID, error) {
	id, err := uuid.Parse(s)
	return ArtifactID{id}, err
}
func ParseAssetID(s string) (AssetID, error) {
	id, err := uuid.Parse(s)
	return AssetID{id}, err
}
func ParseGrantID(s string) (GrantID, error) {
	id, err := uuid.Parse(s)
	return GrantID{id}, err
}
func ParseMigrationSourceID(s string) (MigrationSourceID, error) {
	id, err := uuid.Parse(s)
	return MigrationSourceID{id}, err
}
func ParseMigrationJobID(s string) (MigrationJobID, error) {
	id, err := uuid.Parse(s)
	return MigrationJobID{id}, err
}

func (id UserID) IsZero() bool            { return id.UUID == uuid.Nil }
func (id TokenID) IsZero() bool           { return id.UUID == uuid.Nil }
func (id PoolID) IsZero() bool            { return id.UUID == uuid.Nil }
func (id RepoID) IsZero() bool            { return id.UUID == uuid.Nil }
func (id BlobID) IsZero() bool            { return id.UUID == uuid.Nil }
func (id ArtifactID) IsZero() bool        { return id.UUID == uuid.Nil }
func (id AssetID) IsZero() bool           { return id.UUID == uuid.Nil }
func (id GrantID) IsZero() bool           { return id.UUID == uuid.Nil }
func (id AuditEventID) IsZero() bool      { return id.UUID == uuid.Nil }
func (id MigrationSourceID) IsZero() bool { return id.UUID == uuid.Nil }
func (id MigrationJobID) IsZero() bool    { return id.UUID == uuid.Nil }

func scanUUID(dst *uuid.UUID, src any) error {
	switch v := src.(type) {
	case nil:
		*dst = uuid.Nil
		return nil
	case string:
		parsed, err := uuid.Parse(v)
		if err != nil {
			return err
		}
		*dst = parsed
		return nil
	case []byte:
		if len(v) == 16 {
			parsed, err := uuid.FromBytes(v)
			if err != nil {
				return err
			}
			*dst = parsed
			return nil
		}
		parsed, err := uuid.ParseBytes(v)
		if err != nil {
			return err
		}
		*dst = parsed
		return nil
	case [16]byte:
		*dst = uuid.UUID(v)
		return nil
	default:
		return fmt.Errorf("cannot scan %T into UUID", src)
	}
}

func (id *UserID) Scan(src any) error                     { return scanUUID(&id.UUID, src) }
func (id UserID) Value() (driver.Value, error)            { return id.UUID.String(), nil }
func (id *TokenID) Scan(src any) error                    { return scanUUID(&id.UUID, src) }
func (id TokenID) Value() (driver.Value, error)           { return id.UUID.String(), nil }
func (id *PoolID) Scan(src any) error                     { return scanUUID(&id.UUID, src) }
func (id PoolID) Value() (driver.Value, error)            { return id.UUID.String(), nil }
func (id *RepoID) Scan(src any) error                     { return scanUUID(&id.UUID, src) }
func (id RepoID) Value() (driver.Value, error)            { return id.UUID.String(), nil }
func (id *BlobID) Scan(src any) error                     { return scanUUID(&id.UUID, src) }
func (id BlobID) Value() (driver.Value, error)            { return id.UUID.String(), nil }
func (id *ArtifactID) Scan(src any) error                 { return scanUUID(&id.UUID, src) }
func (id ArtifactID) Value() (driver.Value, error)        { return id.UUID.String(), nil }
func (id *AssetID) Scan(src any) error                    { return scanUUID(&id.UUID, src) }
func (id AssetID) Value() (driver.Value, error)           { return id.UUID.String(), nil }
func (id *GrantID) Scan(src any) error                    { return scanUUID(&id.UUID, src) }
func (id GrantID) Value() (driver.Value, error)           { return id.UUID.String(), nil }
func (id *AuditEventID) Scan(src any) error               { return scanUUID(&id.UUID, src) }
func (id AuditEventID) Value() (driver.Value, error)      { return id.UUID.String(), nil }
func (id *MigrationSourceID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id MigrationSourceID) Value() (driver.Value, error) { return id.UUID.String(), nil }
func (id *MigrationJobID) Scan(src any) error             { return scanUUID(&id.UUID, src) }
func (id MigrationJobID) Value() (driver.Value, error)    { return id.UUID.String(), nil }

type BuildID struct{ uuid.UUID }

func NewBuildID() BuildID { return BuildID{uuid.New()} }
func ParseBuildID(s string) (BuildID, error) {
	id, err := uuid.Parse(s)
	return BuildID{id}, err
}
func (id BuildID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *BuildID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id BuildID) Value() (driver.Value, error) { return id.String(), nil }

type BuildPromotionID struct{ uuid.UUID }

func NewBuildPromotionID() BuildPromotionID { return BuildPromotionID{uuid.New()} }
func ParseBuildPromotionID(s string) (BuildPromotionID, error) {
	id, err := uuid.Parse(s)
	return BuildPromotionID{id}, err
}
func (id BuildPromotionID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *BuildPromotionID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id BuildPromotionID) Value() (driver.Value, error) { return id.String(), nil }

type RoutingRuleID struct{ uuid.UUID }

func NewRoutingRuleID() RoutingRuleID { return RoutingRuleID{uuid.New()} }
func ParseRoutingRuleID(s string) (RoutingRuleID, error) {
	id, err := uuid.Parse(s)
	return RoutingRuleID{id}, err
}
func (id RoutingRuleID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *RoutingRuleID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id RoutingRuleID) Value() (driver.Value, error) { return id.String(), nil }

type SelectorID struct{ uuid.UUID }

func NewSelectorID() SelectorID { return SelectorID{uuid.New()} }
func ParseSelectorID(s string) (SelectorID, error) {
	id, err := uuid.Parse(s)
	return SelectorID{id}, err
}
func (id SelectorID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *SelectorID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id SelectorID) Value() (driver.Value, error) { return id.String(), nil }

type WorkloadOIDCProviderID struct{ uuid.UUID }

func NewWorkloadOIDCProviderID() WorkloadOIDCProviderID { return WorkloadOIDCProviderID{uuid.New()} }
func ParseWorkloadOIDCProviderID(s string) (WorkloadOIDCProviderID, error) {
	id, err := uuid.Parse(s)
	return WorkloadOIDCProviderID{id}, err
}
func (id WorkloadOIDCProviderID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *WorkloadOIDCProviderID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id WorkloadOIDCProviderID) Value() (driver.Value, error) { return id.String(), nil }

type RetentionPlanID struct{ uuid.UUID }

func NewRetentionPlanID() RetentionPlanID { return RetentionPlanID{uuid.New()} }
func ParseRetentionPlanID(s string) (RetentionPlanID, error) {
	id, err := uuid.Parse(s)
	return RetentionPlanID{id}, err
}
func (id RetentionPlanID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *RetentionPlanID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id RetentionPlanID) Value() (driver.Value, error) { return id.UUID.String(), nil }

type RetentionDefinitionID struct{ uuid.UUID }

func NewRetentionDefinitionID() RetentionDefinitionID { return RetentionDefinitionID{uuid.New()} }
func ParseRetentionDefinitionID(s string) (RetentionDefinitionID, error) {
	id, err := uuid.Parse(s)
	return RetentionDefinitionID{id}, err
}
func (id RetentionDefinitionID) IsZero() bool                 { return id.UUID == uuid.Nil }
func (id *RetentionDefinitionID) Scan(src any) error          { return scanUUID(&id.UUID, src) }
func (id RetentionDefinitionID) Value() (driver.Value, error) { return id.String(), nil }
