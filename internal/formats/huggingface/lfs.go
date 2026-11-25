package huggingface

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

const lfsMediaType = "application/vnd.git-lfs+json"

type lfsObject struct {
	OID  string `json:"oid"`
	Size int64  `json:"size"`
}

type lfsRequest struct {
	Operation string      `json:"operation"`
	HashAlgo  string      `json:"hash_algo"`
	Transfers []string    `json:"transfers"`
	Objects   []lfsObject `json:"objects"`
}

type lfsAction struct {
	Href string `json:"href"`
}

type lfsError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type lfsResult struct {
	lfsObject
	Authenticated bool                 `json:"authenticated"`
	Actions       map[string]lfsAction `json:"actions,omitempty"`
	Error         *lfsError            `json:"error,omitempty"`
}

func validOID(oid string) bool {
	if len(oid) != 64 || strings.ToLower(oid) != oid {
		return false
	}
	_, err := hex.DecodeString(oid)
	return err == nil
}

func batchModel(relPath string) string {
	id, ok := strings.CutSuffix(relPath, ".git/info/lfs/objects/batch")
	if ok && validModelID(id) {
		return id
	}
	return ""
}

func serveBatch(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, id string) error {
	ctx := r.Context()
	var in lfsRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if decoder.Decode(&in) != nil || decoder.Decode(new(json.RawMessage)) != io.EOF || len(in.Objects) > 1000 {
		return domain.InvalidInput("invalid Git LFS batch request")
	}
	perm := domain.PermRead
	switch in.Operation {
	case "upload":
		if req.Repository.Type != domain.RepoTypeHosted {
			http.Error(w, "Git LFS upload requires a hosted repository", http.StatusMethodNotAllowed)
			return nil
		}
		perm = domain.PermWrite
	case "download":
	default:
		return domain.InvalidInput("unsupported Git LFS operation")
	}
	if err := rt.Authorize(ctx, req.Principal, req.Repository, perm); err != nil {
		return err
	}
	if in.HashAlgo != "" && in.HashAlgo != "sha256" {
		return domain.InvalidInput("Git LFS requires sha256")
	}
	if len(in.Transfers) > 0 {
		basic := false
		for _, transfer := range in.Transfers {
			basic = basic || transfer == "basic"
		}
		if !basic {
			return domain.InvalidInput("Git LFS requires basic transfer")
		}
	}
	repos, err := members(ctx, rt, req)
	if err != nil {
		return err
	}
	results := make([]lfsResult, 0, len(in.Objects))
	for _, object := range in.Objects {
		result := lfsResult{lfsObject: object, Authenticated: false}
		if !validOID(object.OID) || object.Size < 0 {
			result.Error = &lfsError{http.StatusUnprocessableEntity, "invalid Git LFS object"}
		} else {
			_, asset, err := findLFS(ctx, rt, repos, object.OID, id)
			found := err == nil
			if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
				return err
			}
			switch {
			case found && asset.SizeBytes != object.Size:
				result.Error = &lfsError{http.StatusUnprocessableEntity, "Git LFS object size mismatch"}
			case !found && in.Operation == "download":
				result.Error = &lfsError{http.StatusNotFound, "Git LFS object not found"}
			case found && in.Operation == "upload":
				// An already registered object requires no upload action.
			default:
				result.Actions = map[string]lfsAction{in.Operation: {Href: repositoryURL(req.BaseURL, req.Repository) + "/lfs/objects/" + object.OID}}
			}
		}
		results = append(results, result)
	}
	raw, err := json.Marshal(struct {
		Transfer string      `json:"transfer"`
		HashAlgo string      `json:"hash_algo"`
		Objects  []lfsResult `json:"objects"`
	}{"basic", "sha256", results})
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", lfsMediaType)
	_, _ = w.Write(raw)
	return nil
}

func findLFS(ctx context.Context, rt spi.Runtime, repos []domain.Repository, oid, id string) (domain.Repository, domain.Asset, error) {
	for _, repo := range repos {
		asset, err := rt.HeadAsset(ctx, repo, "lfs/objects/"+oid)
		if err == nil && asset.SHA256 == oid {
			return repo, asset, nil
		}
		if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
			return domain.Repository{}, domain.Asset{}, err
		}
		assets, err := modelAssets(ctx, rt, repo, id, "")
		if err != nil {
			return domain.Repository{}, domain.Asset{}, err
		}
		for _, asset := range assets {
			if asset.SHA256 == oid {
				return repo, asset, nil
			}
		}
	}
	return domain.Repository{}, domain.Asset{}, domain.NotFound("Git LFS object not found")
}

func serveLFSObject(w http.ResponseWriter, r *http.Request, rt spi.Runtime, req spi.ProtocolRequest, parts []string) error {
	if len(parts) != 3 || parts[1] != "objects" || !validOID(parts[2]) || r.Method == http.MethodDelete {
		return domain.NotFound("Git LFS object not found")
	}
	oid := parts[2]
	if r.Method == http.MethodPut {
		asset, err := rt.PutAsset(r.Context(), spi.PutAssetRequest{Repository: req.Repository, RelPath: req.RelPath,
			ContentType: "application/octet-stream", Body: r.Body, ExpectedSHA256: oid})
		if err != nil {
			return err
		}
		w.Header().Set("X-Checksum-Sha256", asset.SHA256)
		w.WriteHeader(http.StatusOK)
		return nil
	}
	repos, err := members(r.Context(), rt, req)
	if err != nil {
		return err
	}
	repo, asset, err := findLFS(r.Context(), rt, repos, oid, "")
	if err != nil {
		return err
	}
	return spi.ServeAsset(w, r, rt, repo, asset.Path, spi.ServeAssetOptions{AllowPresignRedirect: true,
		ContentTypeOverride: "application/octet-stream", AssetHeaders: func(h http.Header, asset domain.Asset) {
			h.Set("X-Linked-Size", strconv.FormatInt(asset.SizeBytes, 10))
		}})
}
