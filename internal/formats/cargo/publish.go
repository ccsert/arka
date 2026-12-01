package cargo

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const (
	maxMetadataLen = 4 << 20   // 4 MiB
	maxCrateLen    = 256 << 20 // 256 MiB
)

type publishDep struct {
	Name               string   `json:"name"`
	VersionReq         string   `json:"version_req"`
	Features           []string `json:"features"`
	Optional           bool     `json:"optional"`
	DefaultFeatures    bool     `json:"default_features"`
	Target             *string  `json:"target"`
	Kind               string   `json:"kind"`
	Registry           *string  `json:"registry,omitempty"`
	ExplicitNameInToml *string  `json:"explicit_name_in_toml,omitempty"`
}

type publishMetadata struct {
	Name        string              `json:"name"`
	Vers        string              `json:"vers"`
	Deps        []publishDep        `json:"deps"`
	Features    map[string][]string `json:"features"`
	Features2   map[string][]string `json:"features2,omitempty"`
	Description string              `json:"description,omitempty"`
	License     string              `json:"license,omitempty"`
	Links       *string             `json:"links,omitempty"`
	RustVersion *string             `json:"rust_version,omitempty"`
}

func (d *Driver) servePublish(w http.ResponseWriter, r *http.Request, repo domain.Repository, rt spi.Runtime) {
	ctx := r.Context()

	var metaLen uint32
	if err := binary.Read(r.Body, binary.LittleEndian, &metaLen); err != nil {
		writeCargoError(w, http.StatusBadRequest, "failed to read metadata length from publish frame")
		return
	}
	if metaLen == 0 || metaLen > maxMetadataLen {
		writeCargoError(w, http.StatusBadRequest, fmt.Sprintf("invalid metadata length %d", metaLen))
		return
	}

	metaBytes := make([]byte, metaLen)
	if _, err := io.ReadFull(r.Body, metaBytes); err != nil {
		writeCargoError(w, http.StatusBadRequest, "truncated metadata in publish frame")
		return
	}

	var meta publishMetadata
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		writeCargoError(w, http.StatusBadRequest, fmt.Sprintf("invalid metadata JSON: %v", err))
		return
	}
	if !isValidCrateName(meta.Name) {
		writeCargoError(w, http.StatusBadRequest, fmt.Sprintf("invalid crate name %q", meta.Name))
		return
	}
	if !isValidVersion(meta.Vers) {
		writeCargoError(w, http.StatusBadRequest, fmt.Sprintf("invalid crate version %q", meta.Vers))
		return
	}

	var crateLen uint32
	if err := binary.Read(r.Body, binary.LittleEndian, &crateLen); err != nil {
		writeCargoError(w, http.StatusBadRequest, "failed to read crate tarball length from publish frame")
		return
	}
	if crateLen == 0 || crateLen > maxCrateLen {
		writeCargoError(w, http.StatusBadRequest, fmt.Sprintf("invalid crate length %d", crateLen))
		return
	}

	f, err := os.CreateTemp("", "arka-cargo-*.crate")
	if err != nil {
		writeError(w, domain.StorageError("create Cargo publish spool", err))
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()

	digest := sha256.New()
	if _, err := io.CopyN(io.MultiWriter(f, digest), r.Body, int64(crateLen)); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			writeCargoError(w, http.StatusBadRequest, "truncated crate tarball in publish frame")
		} else {
			writeError(w, domain.StorageError("stage Cargo archive", err))
		}
		return
	}

	if err := d.publishCrate(ctx, repo, meta, io.NewSectionReader(f, 0, int64(crateLen)), hex.EncodeToString(digest.Sum(nil)), rt); err != nil {
		writeError(w, err)
		return
	}

	resp := struct {
		Warnings struct {
			InvalidCategories []string `json:"invalid_categories"`
			InvalidBadges     []string `json:"invalid_badges"`
			Other             []string `json:"other"`
		} `json:"warnings"`
	}{}
	resp.Warnings.InvalidCategories = []string{}
	resp.Warnings.InvalidBadges = []string{}
	resp.Warnings.Other = []string{}
	raw, _ := json.Marshal(resp)
	writeJSONBytes(w, r, http.StatusOK, raw)
}

func (d *Driver) publishCrate(ctx context.Context, repo domain.Repository, meta publishMetadata, crate io.Reader, checksum string, rt spi.Runtime) error {
	sparsePath, err := SparseIndexPath(meta.Name)
	if err != nil {
		return err
	}
	indexAssetPath := "index/" + sparsePath
	cratePath := fmt.Sprintf("crates/%s/%s/%s-%s.crate", meta.Name, meta.Vers, meta.Name, meta.Vers)
	coord := buildCoord(meta.Name, meta.Vers, meta.Description, meta.License)
	return spi.WithRepositoryAssetLock(ctx, rt, repo, indexAssetPath, func(ctx context.Context) error {
		entries, err := d.readLocalIndexEntries(ctx, repo, indexAssetPath, rt)
		if err != nil {
			return err
		}
		entry := buildIndexEntry(meta, checksum)
		updated := false
		for i := range entries {
			if entries[i].Vers == entry.Vers {
				// Retrying the archive publication must not undo a yank.
				entry.Yanked = entries[i].Yanked
				entries[i] = entry
				updated = true
				break
			}
		}
		if !updated {
			entries = append(entries, entry)
		}
		raw, err := marshalIndexEntries(entries)
		if err != nil {
			return err
		}
		if _, err := rt.PutAsset(ctx, spi.PutAssetRequest{
			Repository:     repo,
			RelPath:        cratePath,
			ContentType:    "application/gzip",
			Body:           crate,
			Coordinate:     coord,
			ExpectedSHA256: checksum,
		}); err != nil {
			return err
		}
		return putSparseIndex(ctx, repo, indexAssetPath, raw, rt)
	})
}

func (d *Driver) serveYankToggle(w http.ResponseWriter, r *http.Request, repo domain.Repository, parsed parsedCargoRoute, yanked bool, rt spi.Runtime) {
	indexAssetPath := "index/" + parsed.sparsePath
	err := spi.WithRepositoryAssetLock(r.Context(), rt, repo, indexAssetPath, func(ctx context.Context) error {
		entries, err := d.readLocalIndexEntries(ctx, repo, indexAssetPath, rt)
		if err != nil {
			return err
		}
		for i := range entries {
			if entries[i].Vers != parsed.version {
				continue
			}
			if err := entries[i].setYanked(yanked); err != nil {
				return err
			}
			raw, err := marshalIndexEntries(entries)
			if err != nil {
				return err
			}
			return putSparseIndex(ctx, repo, indexAssetPath, raw, rt)
		}
		return domain.NotFound(fmt.Sprintf("crate %s@%s not found", parsed.crateName, parsed.version))
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSONBytes(w, r, http.StatusOK, []byte(`{"ok":true}`))
}
