package gitlfs

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)

const mediaType = "application/vnd.git-lfs+json"

var oidPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "gitlfs", DisplayName: "Git LFS", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true}}
}

func objectPath(oid string) string {
	return "objects/" + oid[:2] + "/" + oid[2:4] + "/" + oid
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return "", nil, err
	}
	if rel == "objects/batch" || rel == "objects/verify" {
		return rel, nil, nil
	}
	oid := parts[len(parts)-1]
	if parts[0] != "objects" || !oidPattern.MatchString(oid) || !(len(parts) == 2 || (len(parts) == 4 && rel == objectPath(oid))) {
		return "", nil, domain.InvalidInput("invalid Git LFS object path")
	}
	return objectPath(oid), &spi.Coordinate{Name: oid, Version: oid}, nil
}

func (d *Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	clean, coord, err := d.ParsePath(strings.TrimPrefix(remote.Path, "/"))
	if err == nil && coord == nil {
		err = domain.InvalidInput("migration requires a Git LFS object")
	}
	return spi.MigrationAssetPlan{TargetPath: clean}, err
}

func (d *Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	clean, coord, err := d.ParsePath(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	if coord == nil {
		return domain.Asset{}, domain.InvalidInput("upload requires a Git LFS object")
	}
	if sha != "" && !strings.EqualFold(sha, coord.Name) {
		return domain.Asset{}, domain.ChecksumMismatch("object SHA-256 differs from OID")
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: clean, Body: body,
		ContentType: "application/octet-stream", Coordinate: coord, ExpectedSHA256: coord.Name})
}

type object struct {
	OID  string `json:"oid"`
	Size *int64 `json:"size"`
}

func (o object) valid() bool { return oidPattern.MatchString(o.OID) && o.Size != nil && *o.Size >= 0 }

type batchRequest struct {
	Operation string   `json:"operation"`
	Transfers []string `json:"transfers,omitempty"`
	HashAlgo  string   `json:"hash_algo,omitempty"`
	Objects   []object `json:"objects"`
}

type action struct {
	Href   string            `json:"href"`
	Header map[string]string `json:"header,omitempty"`
}

type objectError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type batchObject struct {
	object
	Actions map[string]action `json:"actions,omitempty"`
	Error   *objectError      `json:"error,omitempty"`
}

type batchResponse struct {
	Transfer string        `json:"transfer"`
	Objects  []batchObject `json:"objects"`
}

func decode(w http.ResponseWriter, r *http.Request, into any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	if dec.Decode(into) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return domain.InvalidInput("invalid Git LFS JSON")
	}
	return nil
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	rel, coord, err := d.ParsePath(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, rel, coord)
	}
	if err != nil {
		spi.ProtocolError(w, err)
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, rel string, coord *spi.Coordinate) error {
	ctx := r.Context()
	write := func(ctx context.Context) error {
		if req.Repository.Type != domain.RepoTypeHosted {
			return &domain.Error{Status: http.StatusMethodNotAllowed, Message: "upload requires a hosted Git LFS repository"}
		}
		return rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite)
	}
	switch {
	case r.Method == http.MethodPost && rel == "objects/batch":
		return serveBatch(w, r, req, rt, write)
	case r.Method == http.MethodPost && rel == "objects/verify":
		if err := write(spi.ProtocolDiscoveryContext(ctx, rt)); err != nil {
			return err
		}
		var item object
		if err := decode(w, r, &item); err != nil {
			return err
		}
		if !item.valid() {
			return domain.InvalidInput("invalid object OID or size")
		}
		ctx = spi.ProtocolAssetContext(ctx, rt, req.Repository, objectPath(item.OID))
		if err := write(ctx); err != nil {
			return err
		}
		asset, err := spi.CheckDownloadAllowed(ctx, rt, req.Repository, objectPath(item.OID))
		if err != nil {
			return err
		}
		if asset.SizeBytes != *item.Size {
			return domain.InvalidInput("stored object size differs")
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut && coord != nil:
		if err := write(ctx); err != nil {
			return err
		}
		if _, err := d.ImportAsset(ctx, rt, req.Repository, rel, "", r.Body, ""); err != nil {
			return err
		}
		w.WriteHeader(http.StatusOK)
	case (r.Method == http.MethodGet || r.Method == http.MethodHead) && coord != nil:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
		return spi.ServePackageDownload(w, r, rt, req, rel, proxyOptions(rt, coord.Name, nil))
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
	return nil
}

func serveBatch(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, write func(context.Context) error) error {
	ctx := r.Context()
	discovery := spi.ProtocolDiscoveryContext(ctx, rt)
	var input batchRequest
	if err := decode(w, r, &input); err != nil {
		return err
	}
	if input.Objects == nil || len(input.Objects) > 1000 || (input.HashAlgo != "" && input.HashAlgo != "sha256") {
		return domain.InvalidInput("invalid Git LFS batch")
	}
	for _, item := range input.Objects {
		if !item.valid() {
			return domain.InvalidInput("invalid object OID or size")
		}
	}
	switch input.Operation {
	case "download":
		if err := rt.Authorize(discovery, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
	case "upload":
		if err := write(discovery); err != nil {
			return err
		}
	default:
		return domain.InvalidInput("unsupported Git LFS batch operation")
	}
	out := batchResponse{Transfer: "basic", Objects: make([]batchObject, 0, len(input.Objects))}
	root := spi.RepositoryURL(req.BaseURL, req.Repository) + "/objects/"
	for _, item := range input.Objects {
		result := batchObject{object: item}
		assetCtx := spi.ProtocolAssetContext(ctx, rt, req.Repository, objectPath(item.OID))
		if input.Operation == "upload" {
			if err := write(assetCtx); err != nil {
				result.Error = lfsError(err)
				out.Objects = append(out.Objects, result)
				continue
			}
			asset, err := rt.HeadAsset(assetCtx, req.Repository, objectPath(item.OID))
			switch {
			case domain.IsCode(err, domain.ErrCodeNotFound):
				result.Actions = map[string]action{"upload": {Href: root + item.OID}, "verify": {Href: root + "verify"}}
			case err != nil:
				result.Error = lfsError(err)
			case asset.SizeBytes != *item.Size:
				result.Error = &objectError{Code: 422, Message: "stored object size differs"}
			}
		} else {
			asset, err := resolveObject(assetCtx, rt, req, item)
			switch {
			case err != nil:
				result.Error = lfsError(err)
			case asset.SizeBytes != *item.Size:
				result.Error = &objectError{Code: 422, Message: "stored object size differs"}
			default:
				result.Actions = map[string]action{"download": {Href: root + item.OID}}
			}
		}
		out.Objects = append(out.Objects, result)
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Cache-Control", "no-store")
	return json.NewEncoder(w).Encode(out)
}

func lfsError(err error) *objectError {
	if domain.IsCode(err, domain.ErrCodeQuarantined) {
		return &objectError{Code: 403, Message: "quarantined"}
	}
	if e, ok := domain.AsError(err); ok {
		return &objectError{Code: e.Status, Message: e.Message}
	}
	return &objectError{Code: 500, Message: "object lookup failed"}
}

func resolveObject(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest, item object) (domain.Asset, error) {
	if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
		return domain.Asset{}, err
	}
	repos, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return domain.Asset{}, err
	}
	for _, repo := range repos {
		asset, err := spi.ResolvePackageDownload(ctx, rt, repo, objectPath(item.OID), proxyOptions(rt, item.OID, item.Size))
		if !domain.IsCode(err, domain.ErrCodeNotFound) {
			return asset, err
		}
	}
	return domain.Asset{}, domain.NotFound("object not found")
}

func proxyOptions(rt spi.Runtime, oid string, size *int64) spi.ProxyCacheOptions {
	return spi.ProxyCacheOptions{Coordinate: &spi.Coordinate{Name: oid, Version: oid}, ExpectedSHA256: oid,
		Fetch: func(ctx context.Context, repo domain.Repository, rel string) (*spi.UpstreamResponse, error) {
			return fetchObject(ctx, rt, repo, rel, oid, size)
		}}
}

func fetchObject(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, oid string, size *int64) (*spi.UpstreamResponse, error) {
	if size == nil {
		// Standard clients negotiate size in a batch before fetching. A direct
		// cache miss can still negotiate with servers which accept an unknown size.
		unknown := int64(0)
		size = &unknown
	}
	data, err := json.Marshal(batchRequest{Operation: "download", Objects: []object{{OID: oid, Size: size}}})
	if err != nil {
		return nil, err
	}
	headers := http.Header{"Accept": {mediaType}, "Content-Type": {mediaType}}
	up, err := spi.FetchPackageUpstream(ctx, rt, repo, "objects/batch", spi.UpstreamFetchOptions{Method: http.MethodPost, Body: bytes.NewReader(data), Headers: headers, ResourcePath: rel})
	if err != nil || up.StatusCode != http.StatusOK {
		return up, err
	}
	defer up.Body.Close()
	var response batchResponse
	if err := json.NewDecoder(http.MaxBytesReader(nil, up.Body, 2<<20)).Decode(&response); err != nil {
		return nil, domain.UpstreamError("invalid upstream LFS batch", err)
	}
	for _, item := range response.Objects {
		if item.OID != oid {
			continue
		}
		if item.Error != nil {
			if item.Error.Code == http.StatusNotFound || item.Error.Code == http.StatusGone {
				break
			}
			return nil, domain.UpstreamError("upstream LFS refused the object", nil)
		}
		download := item.Actions["download"]
		if download.Href == "" {
			break
		}
		headers := http.Header{}
		for name, value := range download.Header {
			headers.Set(name, value)
		}
		return spi.FetchPackageUpstream(ctx, rt, repo, rel, spi.UpstreamFetchOptions{Reference: spi.ResolveUpstreamReference(up.URL, download.Href), Headers: headers})
	}
	return &spi.UpstreamResponse{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: ".lfsconfig", Language: "ini", Content: "[lfs]\n  url = " + root},
		{Title: "Push or pull LFS objects", Language: "bash", Content: "git lfs push origin main\ngit lfs pull"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Compare: spi.Unversioned}
}
