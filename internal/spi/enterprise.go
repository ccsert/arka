package spi

import (
	"context"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type WebhookStore interface {
	CreateWebhook(ctx context.Context, wh domain.Webhook) (domain.Webhook, error)
	GetWebhook(ctx context.Context, id domain.WebhookID) (domain.Webhook, error)
	ListWebhooks(ctx context.Context) ([]domain.Webhook, error)
	UpdateWebhook(ctx context.Context, id domain.WebhookID, patch domain.WebhookUpdate) (domain.Webhook, error)
	DeleteWebhook(ctx context.Context, id domain.WebhookID) error
	InsertWebhookDelivery(ctx context.Context, d domain.WebhookDelivery) error
	GetWebhookDelivery(ctx context.Context, id domain.WebhookDeliveryID) (domain.WebhookDelivery, error)
	ListWebhookDeliveries(ctx context.Context, webhookID domain.WebhookID, limit int) ([]domain.WebhookDelivery, error)
}

type RetentionStore interface {
	UpsertRetentionPolicy(ctx context.Context, pol domain.RetentionPolicy) (domain.RetentionPolicy, error)
	CreateRetentionPolicy(ctx context.Context, pol domain.RetentionPolicy) (domain.RetentionPolicy, error)
	GetRetentionPolicyByRepo(ctx context.Context, repoID domain.RepoID) (domain.RetentionPolicy, error)
	ListRetentionPolicies(ctx context.Context) ([]domain.RetentionPolicy, error)
	TouchRetentionPolicyRun(ctx context.Context, repoID domain.RepoID, at time.Time) error
	DeleteRetentionPolicy(ctx context.Context, repoID domain.RepoID) error
	ListUnreferencedBlobs(ctx context.Context, limit int) ([]domain.Blob, error)
	// CollectBlob durably claims an unreferenced blob before invoking remove
	// outside the database transaction with the address of the claimed generation.
	CollectBlob(ctx context.Context, blob domain.Blob, remove func(context.Context, string) error) (bool, error)
}

type OIDCStore interface {
	UpsertOIDCProvider(ctx context.Context, p domain.OIDCProvider) (domain.OIDCProvider, error)
	GetOIDCProvider(ctx context.Context, id domain.OIDCProviderID) (domain.OIDCProvider, error)
	GetOIDCProviderByName(ctx context.Context, name string) (domain.OIDCProvider, error)
	ListOIDCProviders(ctx context.Context) ([]domain.OIDCProvider, error)
	DeleteOIDCProvider(ctx context.Context, id domain.OIDCProviderID) error
}

// EnterpriseStore groups optional enterprise capability stores implemented cleanly by postgres.Store.
type EnterpriseStore interface {
	WebhookStore
	RetentionStore
	OIDCStore
	PromoteRepositoryToHosted(ctx context.Context, id domain.RepoID) (domain.Repository, error)
}
