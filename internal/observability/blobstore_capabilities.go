package observability

import "github.com/ccsert/arka/internal/spi"

type observedBlobStore interface {
	spi.BlobStore
	spi.KeyedBlobStore
	spi.VerifiedMigrationBlobCopier
	instrumented()
}

// withStorageCapabilities keeps the method set of each download wrapper
// and adds only the storage interfaces implemented by the underlying store.
func withStorageCapabilities(store observedBlobStore, inventory spi.GenerationObjectInventory, staging spi.StagingStore) spi.BlobStore {
	if inventory == nil && staging == nil {
		return store
	}
	switch b := store.(type) {
	case *instrumentedFullBlobStore:
		switch {
		case inventory != nil && staging != nil:
			return &struct {
				*instrumentedFullBlobStore
				spi.GenerationObjectInventory
				spi.StagingStore
			}{b, inventory, staging}
		case inventory != nil:
			return &struct {
				*instrumentedFullBlobStore
				spi.GenerationObjectInventory
			}{b, inventory}
		default:
			return &struct {
				*instrumentedFullBlobStore
				spi.StagingStore
			}{b, staging}
		}
	case *instrumentedPresignBlobStore:
		switch {
		case inventory != nil && staging != nil:
			return &struct {
				*instrumentedPresignBlobStore
				spi.GenerationObjectInventory
				spi.StagingStore
			}{b, inventory, staging}
		case inventory != nil:
			return &struct {
				*instrumentedPresignBlobStore
				spi.GenerationObjectInventory
			}{b, inventory}
		default:
			return &struct {
				*instrumentedPresignBlobStore
				spi.StagingStore
			}{b, staging}
		}
	case *instrumentedRangeBlobStore:
		switch {
		case inventory != nil && staging != nil:
			return &struct {
				*instrumentedRangeBlobStore
				spi.GenerationObjectInventory
				spi.StagingStore
			}{b, inventory, staging}
		case inventory != nil:
			return &struct {
				*instrumentedRangeBlobStore
				spi.GenerationObjectInventory
			}{b, inventory}
		default:
			return &struct {
				*instrumentedRangeBlobStore
				spi.StagingStore
			}{b, staging}
		}
	default:
		switch {
		case inventory != nil && staging != nil:
			return &struct {
				observedBlobStore
				spi.GenerationObjectInventory
				spi.StagingStore
			}{store, inventory, staging}
		case inventory != nil:
			return &struct {
				observedBlobStore
				spi.GenerationObjectInventory
			}{store, inventory}
		default:
			return &struct {
				observedBlobStore
				spi.StagingStore
			}{store, staging}
		}
	}
}
