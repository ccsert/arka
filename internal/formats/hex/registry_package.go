package hex

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type registryRelease struct {
	version    string
	fields     []byte
	advisories [][]byte
}

type registryRequirement struct {
	Requirement string `json:"requirement"`
	App         string `json:"app"`
	Repository  string `json:"repository"`
	Optional    bool   `json:"optional"`
}

func (d *Driver) registryPackage(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest, name string) ([]byte, error) {
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return nil, err
	}
	var releases []registryRelease
	seen := make(map[string]bool)
	for _, member := range members {
		add := func(version string, load func() (registryRelease, error)) error {
			if seen[version] {
				return nil
			}
			c := &spi.Coordinate{Name: name, Version: version}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(c))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[version] = true
				return nil
			}
			if err != nil || !visible {
				return err
			}
			release, err := load()
			if err != nil {
				return err
			}
			seen[version] = true
			releases = append(releases, release)
			return nil
		}
		if member.Type == domain.RepoTypeProxy {
			payload, upstream, err := readUpstreamRegistry(ctx, rt, member, "packages/"+name)
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return nil, err
			}
			remote, err := decodeRegistryPackage(payload, upstream, name)
			if err != nil {
				return nil, domain.UpstreamError("invalid Hex upstream package record", err)
			}
			for _, release := range remote {
				if err := add(release.version, func() (registryRelease, error) { return release, nil }); err != nil {
					return nil, err
				}
			}
			continue
		}
		err = d.walkTarballs(ctx, rt, member, "tarballs/"+name+"-", func(c *spi.Coordinate, asset domain.Asset) error {
			return add(c.Version, func() (registryRelease, error) {
				return hostedRegistryRelease(ctx, rt, member, c, asset)
			})
		})
		if err != nil {
			return nil, err
		}
	}
	if len(releases) == 0 {
		return nil, domain.NotFound("Hex package not found")
	}
	slices.SortFunc(releases, func(a, b registryRelease) int {
		return compareRegistryVersions(a.version, b.version)
	})
	return encodeRegistryPackage(req.Repository.Name, name, releases), nil
}

func hostedRegistryRelease(ctx context.Context, rt spi.Runtime, repo domain.Repository, c *spi.Coordinate, asset domain.Asset) (registryRelease, error) {
	invalid := domain.InvalidState("invalid stored Hex release metadata")
	var meta struct {
		InnerChecksum string          `json:"_inner_checksum"`
		Requirements  json.RawMessage `json:"requirements"`
	}
	path := archivePath(c)
	raw, err := spi.ReadStoredPackageMetadata(ctx, rt, repo, path+".json")
	if err != nil && !domain.IsCode(err, domain.ErrCodeNotFound) {
		return registryRelease{}, err
	}
	if err == nil && json.Unmarshal(raw, &meta) != nil {
		return registryRelease{}, invalid
	}
	if meta.InnerChecksum == "" {
		// Existing packages have no precomputed checksum in their companion.
		body, err := spi.OpenMetadataInput(ctx, rt, repo, asset)
		if err != nil {
			return registryRelease{}, err
		}
		defer body.Close()
		file, _, cleanup, err := spi.SpoolPackage(body, spi.PackageArchiveLimit)
		if err != nil {
			return registryRelease{}, err
		}
		defer cleanup()
		metadata, err := readPackage(file)
		if err != nil {
			return registryRelease{}, err
		}
		meta.InnerChecksum, _ = metadata[innerChecksumField].(string)
		if len(meta.Requirements) == 0 {
			meta.Requirements, err = json.Marshal(metadata["requirements"])
			if err != nil {
				return registryRelease{}, err
			}
		}
	}
	inner, innerErr := hex.DecodeString(meta.InnerChecksum)
	outer, outerErr := hex.DecodeString(asset.SHA256)
	if innerErr != nil || outerErr != nil || len(inner) != sha256.Size || len(outer) != sha256.Size {
		return registryRelease{}, invalid
	}
	var requirements map[string]registryRequirement
	if len(meta.Requirements) != 0 && string(meta.Requirements) != "[]" && json.Unmarshal(meta.Requirements, &requirements) != nil {
		return registryRelease{}, invalid
	}
	fields := appendWireString(nil, 1, c.Version)
	fields = appendWireBytes(fields, 2, inner)
	names := make([]string, 0, len(requirements))
	for name := range requirements {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		dep := requirements[name]
		fields = appendWireBytes(fields, 3, encodeRegistryRequirement(name, dep, repo.Name))
	}
	fields = appendWireBytes(fields, 5, outer)
	if !asset.CreatedAt.IsZero() {
		fields = appendWireBytes(fields, 7, encodeRegistryTimestamp(asset.CreatedAt))
	}
	return registryRelease{version: c.Version, fields: fields}, nil
}

func encodeRegistryTimestamp(t time.Time) []byte {
	out := appendWireVarint(nil, 1, uint64(t.Unix()))
	return appendWireVarint(out, 2, uint64(t.Nanosecond()))
}

func encodeRegistryRequirement(name string, dep registryRequirement, source string) []byte {
	out := appendWireString(nil, 1, name)
	out = appendWireString(out, 2, dep.Requirement)
	if dep.Optional {
		out = appendWireVarint(out, 3, 1)
	}
	if dep.App != "" && dep.App != name {
		out = appendWireString(out, 4, dep.App)
	}
	if dep.Repository != "" && dep.Repository != source {
		out = appendWireString(out, 5, dep.Repository)
	}
	return out
}

func encodeRegistryPackage(repo, name string, releases []registryRelease) []byte {
	out := appendWireString(nil, 2, name)
	out = appendWireString(out, 3, repo)
	advisoryIndex := map[string]uint64{}
	var advisories [][]byte
	for _, release := range releases {
		fields := append([]byte(nil), release.fields...)
		for _, advisory := range release.advisories {
			key := string(advisory)
			index, ok := advisoryIndex[key]
			if !ok {
				index = uint64(len(advisories))
				advisories = append(advisories, advisory)
				advisoryIndex[key] = index
			}
			fields = appendWireVarint(fields, 6, index)
		}
		out = appendWireBytes(out, 1, fields)
	}
	for _, advisory := range advisories {
		out = appendWireBytes(out, 4, advisory)
	}
	return out
}

func decodeRegistryPackage(raw []byte, repo, name string) ([]registryRelease, error) {
	var pkg, origin string
	var messages, advisories [][]byte
	for f, err := range wireFields(raw) {
		if err != nil {
			return nil, err
		}
		if f.kind != wireBytes {
			continue
		}
		switch f.number {
		case 1:
			messages = append(messages, f.bytes)
		case 2:
			pkg = string(f.bytes)
		case 3:
			origin = string(f.bytes)
		case 4:
			advisories = append(advisories, f.bytes)
		}
	}
	if origin != repo || pkg != name {
		return nil, errRegistryWire
	}
	releases := make([]registryRelease, 0, len(messages))
	for _, message := range messages {
		release, err := decodeRegistryRelease(message, repo, advisories)
		if err != nil {
			return nil, err
		}
		releases = append(releases, release)
	}
	return releases, nil
}

func decodeRegistryRelease(raw []byte, repo string, advisories [][]byte) (registryRelease, error) {
	var release registryRelease
	var inner, outer []byte
	var indexes []uint64
	for f, err := range wireFields(raw) {
		if err != nil {
			return registryRelease{}, err
		}
		switch f.number {
		case 1:
			release.version = string(f.bytes)
		case 2:
			inner = f.bytes
		case 3:
			// Relative dependencies still resolve through the same visible Group or Proxy.
			var dependency []byte
			for d, err := range wireFields(f.bytes) {
				if err != nil {
					return registryRelease{}, err
				}
				if d.number != 5 || string(d.bytes) != repo {
					dependency = append(dependency, d.raw...)
				}
			}
			release.fields = appendWireBytes(release.fields, 3, dependency)
			continue
		case 5:
			outer = f.bytes
		case 6:
			indexes, err = appendWireIndexes(indexes, f)
			if err != nil {
				return registryRelease{}, err
			}
			continue
		}
		release.fields = append(release.fields, f.raw...)
	}
	if !spi.ValidPackageSemver(release.version) || len(inner) != sha256.Size || (outer != nil && len(outer) != sha256.Size) {
		return registryRelease{}, errRegistryWire
	}
	for _, index := range indexes {
		if index >= uint64(len(advisories)) {
			return registryRelease{}, errRegistryWire
		}
		release.advisories = append(release.advisories, advisories[index])
	}
	return release, nil
}
