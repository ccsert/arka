package spi

import (
	"context"

	"github.com/ccsert/arka/internal/domain"
)

type WorkloadOIDCStore interface {
	ListWorkloadOIDCProviders(context.Context) ([]domain.WorkloadOIDCProvider, error)
	CreateWorkloadOIDCProvider(context.Context, domain.WorkloadOIDCProvider) (domain.WorkloadOIDCProvider, error)
	GetWorkloadOIDCProvider(context.Context, domain.WorkloadOIDCProviderID) (domain.WorkloadOIDCProvider, error)
	GetWorkloadOIDCProviderByName(context.Context, string) (domain.WorkloadOIDCProvider, error)
	UpdateWorkloadOIDCProvider(context.Context, domain.WorkloadOIDCProvider) (domain.WorkloadOIDCProvider, error)
	DeleteWorkloadOIDCProvider(context.Context, domain.WorkloadOIDCProviderID) error
	IssueWorkloadOIDCToken(context.Context, domain.WorkloadOIDCProvider, domain.APIToken, domain.AuditEvent) error
}
