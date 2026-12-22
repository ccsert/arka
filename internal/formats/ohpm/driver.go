package ohpm

import (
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

func (*Driver) AllowsOverwrite(key string) bool { return strings.HasSuffix(key, "/packument.json") }

func New() *Driver { return &Driver{} }
func (*Driver) Descriptor() spi.FormatDescriptor {
	return spi.FormatDescriptor{Name: "ohpm", DisplayName: "OpenHarmony Package Manager", Capabilities: spi.FormatCapabilities{Hosted: true, Proxy: true, Group: true, NexusPathCompat: true, HostedDirectoryDelete: true}}
}

var packageName = regexp.MustCompile(`^(?:@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)

type route struct {
	pkg, file, tag, kind string
}

func parseRoute(rel string) (route, error) {
	parts, err := spi.PackagePathParts(rel)
	if err != nil {
		return route{}, err
	}
	out := route{kind: "packument"}
	if strings.HasPrefix(rel, "-/package/") {
		parts = parts[2:]
		out.kind = "tags"
	}
	n := 1
	if len(parts) > 0 && strings.HasPrefix(parts[0], "@") {
		n = 2
	}
	if len(parts) < n || !packageName.MatchString(strings.Join(parts[:n], "/")) {
		return route{}, domain.InvalidInput("invalid OHPM package name")
	}
	out.pkg = strings.Join(parts[:n], "/")
	tail := parts[n:]
	switch {
	case out.kind == "tags":
		if len(tail) >= 1 && len(tail) <= 2 && tail[0] == "dist-tags" {
			if len(tail) == 2 {
				out.tag = tail[1]
			}
			return out, nil
		}
	case len(tail) == 0, len(tail) == 1 && tail[0] == "packument.json":
		return out, nil
	case len(tail) == 2 && tail[0] == "-" && isArchive(tail[1]):
		out.kind, out.file = "archive", tail[1]
		return out, nil
	}
	return route{}, domain.InvalidInput("invalid OHPM package path")
}

func isArchive(file string) bool {
	return strings.HasSuffix(file, ".har") || strings.HasSuffix(file, ".tgz")
}

func (p route) archive(file string) string { return p.pkg + "/-/" + file }
func (p route) metadata() string           { return p.pkg + "/packument.json" }

func (p route) coordinate() *spi.Coordinate {
	ns, name, scoped := strings.Cut(p.pkg, "/")
	if !scoped {
		ns, name = "", ns
	}
	return &spi.Coordinate{Namespace: strings.TrimPrefix(ns, "@"), Name: name, Version: inferVersion(p.pkg, p.file)}
}

func (*Driver) ParsePath(rel string) (string, *spi.Coordinate, error) {
	p, err := parseRoute(rel)
	if err != nil {
		return "", nil, err
	}
	switch p.kind {
	case "packument":
		rel = p.metadata()
	case "archive":
		rel = p.archive(p.file)
	}
	return rel, p.coordinate(), nil
}

func (*Driver) PlanMigrationAsset(remote spi.RemoteAsset) (spi.MigrationAssetPlan, error) {
	p, err := parseRoute(strings.TrimPrefix(remote.Path, "/"))
	if err != nil {
		return spi.MigrationAssetPlan{}, err
	}
	switch p.kind {
	case "archive":
		return spi.MigrationAssetPlan{TargetPath: p.archive(p.file)}, nil
	case "packument":
		return spi.MigrationAssetPlan{TargetPath: p.metadata()}, nil
	default:
		return spi.MigrationAssetPlan{SkipGenerated: true}, nil
	}
}

func (*Driver) ImportAsset(ctx context.Context, rt spi.Runtime, repo domain.Repository, rel, _ string, body io.Reader, sha string) (domain.Asset, error) {
	p, err := parseRoute(strings.TrimPrefix(rel, "/"))
	if err != nil {
		return domain.Asset{}, err
	}
	switch p.kind {
	case "archive":
		return putArchive(ctx, rt, repo, p, p.file, p.coordinate().Version, body, sha)
	case "packument":
		raw, err := boundedJSON(body)
		if err != nil {
			return domain.Asset{}, err
		}
		if _, err := decodePackument(raw, p.pkg); err != nil {
			return domain.Asset{}, err
		}
		return storePackument(ctx, rt, repo, p, raw, sha)
	default:
		return domain.Asset{}, domain.InvalidInput("migration requires a packument or archive")
	}
}

func (d *Driver) Serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime) {
	if r.Method == http.MethodPost && req.RelPath == "login" && r.Header.Get("Command") == "login" {
		if err := serveLogin(w, r, req.Repository, rt); err != nil {
			spi.ProtocolError(w, err)
		}
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(req.RelPath, "stream/") {
		// The native client falls back to the JSON attachment route on 404.
		spi.ProtocolError(w, domain.NotFound("OHPM streaming upload route not found"))
		return
	}
	p, err := parseRoute(req.RelPath)
	if err == nil {
		err = d.serve(w, r, req, rt, p)
	}
	if err != nil {
		spi.ProtocolError(w, err)
	}
}

func (d *Driver) serve(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, p route) error {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermRead); err != nil {
			return err
		}
		if p.kind == "archive" {
			return spi.ServePackageDownload(w, r, rt, req, p.archive(p.file), archiveOptions(rt, p))
		}
		return servePackument(w, r, req, rt, p)
	case http.MethodPut, http.MethodDelete:
		if req.Repository.Type != domain.RepoTypeHosted {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return nil
		}
		if err := rt.Authorize(ctx, req.Principal, req.Repository, domain.PermWrite); err != nil {
			return err
		}
		var status int
		err := spi.WithRepositoryAssetLock(ctx, rt, req.Repository, p.metadata(), func(ctx context.Context) error {
			var err error
			status, err = d.mutate(r.WithContext(ctx), req, rt, p)
			return err
		})
		if err != nil {
			return err
		}
		if p.kind == "packument" && status == http.StatusCreated {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(struct {
				OK bool `json:"ok"`
			}{OK: true})
			return nil
		}
		w.WriteHeader(status)
		return nil
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
}

func (d *Driver) mutate(r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, p route) (int, error) {
	switch p.kind {
	case "tags":
		return http.StatusNoContent, updateTags(r, rt, req.Repository, p)
	case "archive":
		if r.Method == http.MethodDelete {
			return http.StatusNoContent, rt.DeleteAsset(r.Context(), req.Repository, p.archive(p.file))
		}
		_, err := d.ImportAsset(r.Context(), rt, req.Repository, p.archive(p.file), "", r.Body, "")
		return http.StatusCreated, err
	case "packument":
		if r.Method == http.MethodPut && req.RelPath == p.pkg {
			return http.StatusCreated, publish(r, rt, req.Repository, p)
		}
	}
	return 0, domain.InvalidInput("invalid OHPM mutation")
}

func (*Driver) ClientSnippets(base string, repo domain.Repository) []spi.ClientSnippet {
	root := spi.RepositoryURL(base, repo)
	return []spi.ClientSnippet{
		{Title: "~/.ohpm/.ohpmrc", Language: "ini", Content: "registry=" + root},
		{Title: "Install a package", Language: "bash", Content: "ohpm install @example/demo --registry '" + root + "'"},
		{Title: "Publish a package", Language: "bash", Content: "ohpm publish demo.har --publish_registry '" + root + "'"},
	}
}

func (*Driver) Presentation() spi.CatalogPresentation {
	return spi.CatalogPresentation{Classify: spi.Archives(spi.Metadata, ".har", ".tgz")}
}

func (*Driver) AssetFacts(asset domain.Asset, art domain.Artifact, read spi.CompanionReader) spi.AssetFacts {
	return spi.RegistryAliases(asset, art, read)
}
