package spi

import (
	"context"
	"github.com/ccsert/arka/internal/domain"
)

type RecoveryBinStore interface {
	ListRecoveryBatches(context.Context, domain.RecoveryFilter) (domain.RecoveryPage, error)
}
