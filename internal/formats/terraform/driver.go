package terraform

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type Driver struct{}

var _ spi.FormatDriver = (*Driver)(nil)
var _ spi.MigrationImportPlanner = (*Driver)(nil)

func New() *Driver                                   { return &Driver{} }
func (*Driver) ValidateConfig(json.RawMessage) error { return nil }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "terraform", DisplayName: "Terraform / OpenTofu", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

type route struct {
	parts      []string
	kind       string
	operation  string
	coordinate *spi.Coordinate
}

func parseRoute(rel string) (route, error) {
	if rel == ".well-known/terraform.json" {
		return route{operation: "discovery"}, nil
	}
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return route{}, err
	}
	api := parts[0] == "v1"
	if api {
		parts = parts[1:]
	}
	var out route
	if len(parts) >= 4 {
		out = route{parts: parts, kind: parts[0], coordinate: &spi.Coordinate{Namespace: parts[1], Name: parts[2]}}
		switch parts[0] {
		case "modules":
			if len(parts) == 6 && !api && isModuleArchive(parts[5]) {
				out.operation = "asset"
			} else if api && len(parts) == 5 && parts[4] == "versions" {
				out.operation = "versions"
			} else if api && len(parts) == 6 && parts[5] == "download" {
				out.operation = "download"
			}
			if len(parts) == 6 {
				out.coordinate.Version = parts[4]
			}
		case "providers":
			if len(parts) == 5 && !api {
				out.coordinate.Version = parts[3]
				if parts[4] == "SHA256SUMS" || parts[4] == "SHA256SUMS.sig" {
					out.operation = "checksums"
				} else if _, ok := providerPlatform(parts[2], parts[3], parts[4]); ok {
					out.operation = "asset"
				}
			} else if api && len(parts) == 4 && parts[3] == "versions" {
				out.operation = "versions"
			} else if api && len(parts) == 7 && parts[4] == "download" {
				out.coordinate.Version = parts[3]
				out.operation = "download"
			}
		}
	}
	if out.operation == "" {
		return route{}, domain.InvalidInput("invalid Terraform registry path")
	}
	c := out.coordinate
	if c != nil {
		c.CatalogNamespace = out.kind + "/" + c.Namespace
		var target platform
		var provider string
		if out.kind == "modules" {
			provider = out.parts[3]
			c.CatalogNamespace += "/" + provider
		} else if out.operation == "asset" {
			target, _ = providerPlatform(c.Name, c.Version, out.parts[4])
		}
		c.VariantAttributes, _ = json.Marshal(struct {
			Kind     string `json:"kind"`
			Provider string `json:"provider,omitempty"`
			OS       string `json:"os,omitempty"`
			Arch     string `json:"arch,omitempty"`
		}{out.kind, provider, target.OS, target.Arch})
	}
	return out, nil
}

func isModuleArchive(file string) bool {
	return strings.HasSuffix(file, ".tar.gz") || strings.HasSuffix(file, ".zip")
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	parsed, err := parseRoute(rel)
	if err != nil {
		return "", nil, err
	}
	return rel, parsed.coordinate, nil
}

func (*Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	rel := strings.TrimPrefix(remote.Path, "/")
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	if parts[0] == "v1" || rel == ".well-known/terraform.json" {
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
	_, err = parseRoute(rel)
	return spi.MigrationAssetPlan{TargetPath: rel}, err
}

func (*Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, ct string, body io.Reader, sha string) (domain.Asset, error) {
	rel = strings.TrimPrefix(rel, "/")
	parsed, err := parseRoute(rel)
	if err != nil {
		return domain.Asset{}, err
	}
	if parsed.operation != "asset" && parsed.operation != "checksums" {
		return domain.Asset{}, domain.InvalidInput("upload requires a Terraform archive or checksum")
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	return rt.PutAsset(ctx, spi.PutAssetRequest{Repository: repo, RelPath: rel, ContentType: ct, Coordinate: parsed.coordinate, Body: body, ExpectedSHA256: sha})
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	parsed, err := parseRoute(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, parsed)
	}
	if err != nil {
		spi.ProtocolError(w, err)
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, parsed route) error {
	ctx := r.Context()
	switch r.Method {
	case http.MethodPut:
		if req.Repository.Type != domain.RepoTypeHosted {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		_, err := d.ImportAsset(ctx, rt, req.Repository, req.RelPath, r.Header.Get("Content-Type"), r.Body, "")
		if err == nil {
			w.WriteHeader(http.StatusCreated)
		}
		return err
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}

	root := spi.RepositoryURL(req.BaseURL, req.Repository)
	switch parsed.operation {
	case "discovery":
		return spi.ServePackageJSON(w, r, "application/json", map[string]string{"modules.v1": root + "/v1/modules/", "providers.v1": root + "/v1/providers/"})
	case "versions":
		return serveVersions(w, r, req, rt, parsed)
	case "download":
		return serveDownload(w, r, req, rt, parsed, root)
	case "checksums":
		return serveChecksums(w, r, req, rt, parsed)
	default:
		return spi.ServePackageDownload(w, r, rt, req, req.RelPath, archiveOptions(rt, parsed))
	}
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	host := "<registry-host>"
	if u, err := url.Parse(root); err == nil && u.Host != "" {
		host = u.Host
	}
	return []spi.ClientSnippet{
		{Title: ".terraformrc with registry service discovery", Language: "hcl", Content: "provider_installation {\n  direct {\n    include = [\"" + host + "/example/*\"]\n  }\n}"},
		{Title: "Module source with registry service discovery", Language: "hcl", Content: "module \"example\" {\n  source = \"" + host + "/example/demo/aws\"\n  version = \"1.0.0\"\n}"},
		{Title: "Module archive source", Language: "hcl", Content: "module \"example\" {\n  source = \"" + root + "/modules/example/demo/aws/1.0.0/demo.zip\"\n}"},
		{Title: "Upload a provider", Language: "bash", Content: "curl --upload-file terraform-provider-demo_1.0.0_linux_amd64.zip '" + root + "/providers/example/demo/1.0.0/terraform-provider-demo_1.0.0_linux_amd64.zip'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Evidence, ".zip", ".tar.gz"), FileAttributes: true}
}
