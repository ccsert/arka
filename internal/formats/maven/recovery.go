package maven

import (
	"path"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

var _ spi.RecoveryMetadataPlanner = (*Driver)(nil)

// Regenerate from both retained and recovered builds. An old XML snapshot
// could hide a newer build, or point to a classifier that no longer exists.
func (*Driver) PlanRecoveryMetadata(files []domain.RecoveryFile, changed []domain.RecoveryMetadata, walk func(string, func(domain.Asset) error) error) ([]spi.RetentionReplacement, error) {
	inventories := make(map[string]*snapshotMetadataInventory)
	for _, change := range changed {
		meta, _, ok := splitMetadataRequest(change.Path)
		if !ok {
			return nil, domain.Conflict("unexpected snapshot metadata path")
		}
		dir := path.Dir(meta)
		if inventories[dir] != nil {
			continue
		}
		inv := newSnapshotMetadataInventory(meta)
		if inv == nil {
			return nil, domain.Conflict("invalid snapshot directory")
		}
		if err := walk(dir+"/", func(a domain.Asset) error { inv.add(a); return nil }); err != nil {
			return nil, err
		}
		inventories[dir] = inv
	}
	for _, file := range files {
		if inv := inventories[path.Dir(file.Path)]; inv != nil {
			inv.add(domain.Asset{Path: file.Path})
		}
	}
	result := make([]spi.RetentionReplacement, 0, len(changed))
	rendered := make(map[string][]byte)
	for _, change := range changed {
		meta, algo, _ := splitMetadataRequest(change.Path)
		data := rendered[meta]
		if data == nil {
			inv := inventories[path.Dir(meta)]
			doc := inv.metadata()
			// Signatures and checksums alone do not establish a resolvable build.
			if len(inv.parts) == 0 {
				doc.Versioning.Snapshot = nil
			}
			raw, err := MarshalMavenMetadata(doc)
			if err != nil {
				return nil, err
			}
			rendered[meta], data = raw, raw
		}
		contentType := "application/xml"
		if algo != "" {
			data = []byte(metadataChecksum(data, algo))
			contentType = "text/plain"
		}
		result = append(result, spi.RetentionReplacement{Path: change.Path, ContentType: contentType, Data: data})
	}
	return result, nil
}
