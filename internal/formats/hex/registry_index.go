package hex

import (
	"context"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"net/http"
	"slices"
	"strings"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

type versionFlags uint8

const (
	versionRetired versionFlags = 1 << iota
	versionAdvisory
)

type registryIndex map[string]map[string]versionFlags

func (d *Driver) serveRegistry(w http.ResponseWriter, r *http.Request, req spi.ProtocolRequest, rt spi.Runtime, path string, c *spi.Coordinate) error {
	key, err := loadRegistrySigningKey()
	if err != nil {
		return err
	}
	if path == "public_key" {
		public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			return err
		}
		spi.ServePackageData(w, r, "application/x-pem-file", pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public}))
		return nil
	}
	var payload []byte
	if c != nil {
		payload, err = d.registryPackage(r.Context(), rt, req, c.Name)
	} else {
		var index registryIndex
		index, err = d.registryIndex(r.Context(), rt, req)
		payload = encodeRegistryIndex(req.Repository.Name, path, index)
	}
	if err != nil {
		return err
	}
	data, err := signRegistry(payload, key)
	if err != nil {
		return err
	}
	spi.ServePackageData(w, r, "application/octet-stream", data)
	return nil
}

func (d *Driver) registryIndex(ctx context.Context, rt spi.Runtime, req spi.ProtocolRequest) (registryIndex, error) {
	members, err := spi.PackageMembers(ctx, rt, req)
	if err != nil {
		return nil, err
	}
	index := make(registryIndex)
	seen := make(map[[2]string]bool)
	for _, member := range members {
		add := func(c *spi.Coordinate, flags versionFlags) error {
			identity := [2]string{c.Name, c.Version}
			if seen[identity] {
				return nil
			}
			visible, err := spi.PackageEntryVisible(ctx, rt, req, member, archivePath(c))
			if domain.IsCode(err, domain.ErrCodeQuarantined) {
				seen[identity] = true
				return nil
			}
			if visible {
				seen[identity] = true
				if index[c.Name] == nil {
					index[c.Name] = make(map[string]versionFlags)
				}
				index[c.Name][c.Version] = flags
			}
			return err
		}
		if member.Type == domain.RepoTypeProxy {
			// Both indexes are built from versions so visibility can be checked at the tarball path.
			payload, origin, err := readUpstreamRegistry(ctx, rt, member, "versions")
			if spi.PackageMemberMiss(err, req) || domain.IsCode(err, domain.ErrCodeQuarantined) {
				continue
			}
			if err != nil {
				return nil, err
			}
			remote, err := decodeRegistryVersions(payload, origin)
			if err != nil {
				return nil, domain.UpstreamError("invalid Hex upstream versions index", err)
			}
			for name, versions := range remote {
				for version, flags := range versions {
					if err := add(&spi.Coordinate{Name: name, Version: version}, flags); err != nil {
						return nil, err
					}
				}
			}
			continue
		}
		if err := d.walkTarballs(ctx, rt, member, "tarballs/", func(c *spi.Coordinate, _ domain.Asset) error {
			return add(c, 0)
		}); err != nil {
			return nil, err
		}
	}
	return index, nil
}

func encodeRegistryIndex(repo, kind string, index registryIndex) []byte {
	names := make([]string, 0, len(index))
	for name := range index {
		names = append(names, name)
	}
	slices.Sort(names)
	out := appendWireString(nil, 2, repo)
	for _, name := range names {
		p := appendWireString(nil, 1, name)
		if kind == "versions" {
			p = appendRegistryVersions(p, index[name])
		}
		out = appendWireBytes(out, 1, p)
	}
	return out
}

func appendRegistryVersions(dst []byte, entries map[string]versionFlags) []byte {
	versions := make([]string, 0, len(entries))
	for version := range entries {
		versions = append(versions, version)
	}
	slices.SortFunc(versions, compareRegistryVersions)
	var retired, advisories []byte
	for i, version := range versions {
		dst = appendWireString(dst, 2, version)
		flags := entries[version]
		if flags&versionRetired != 0 {
			retired = binary.AppendUvarint(retired, uint64(i))
		}
		if flags&versionAdvisory != 0 {
			advisories = binary.AppendUvarint(advisories, uint64(i))
		}
	}
	if len(retired) > 0 {
		dst = appendWireBytes(dst, 3, retired)
	}
	if len(advisories) > 0 {
		dst = appendWireBytes(dst, 5, advisories)
	}
	return dst
}

func compareRegistryVersions(a, b string) int {
	if order := spi.ComparePackageSemver(a, b); order != 0 {
		return order
	}
	return strings.Compare(a, b)
}

func decodeRegistryVersions(payload []byte, repo string) (registryIndex, error) {
	index := make(registryIndex)
	var origin string
	for f, err := range wireFields(payload) {
		if err != nil {
			return nil, err
		}
		if f.kind != wireBytes {
			continue
		}
		switch f.number {
		case 1:
			name, versions, err := decodeRegistryVersionList(f.bytes)
			if err != nil {
				return nil, err
			}
			index[name] = versions
		case 2:
			origin = string(f.bytes)
		}
	}
	if origin != repo {
		return nil, errRegistryWire
	}
	return index, nil
}

func decodeRegistryVersionList(raw []byte) (string, map[string]versionFlags, error) {
	var name string
	var versions []string
	var retired, advisories []uint64
	for f, err := range wireFields(raw) {
		if err != nil {
			return "", nil, err
		}
		switch f.number {
		case 1:
			name = string(f.bytes)
		case 2:
			version := string(f.bytes)
			if !spi.ValidPackageSemver(version) {
				return "", nil, errRegistryWire
			}
			versions = append(versions, version)
		case 3:
			retired, err = appendWireIndexes(retired, f)
		case 5:
			advisories, err = appendWireIndexes(advisories, f)
		}
		if err != nil {
			return "", nil, err
		}
	}
	if !namePattern.MatchString(name) {
		return "", nil, errRegistryWire
	}
	out := make(map[string]versionFlags, len(versions))
	for _, version := range versions {
		out[version] = 0
	}
	for _, i := range retired {
		if i >= uint64(len(versions)) {
			return "", nil, errRegistryWire
		}
		out[versions[i]] |= versionRetired
	}
	for _, i := range advisories {
		if i >= uint64(len(versions)) {
			return "", nil, errRegistryWire
		}
		out[versions[i]] |= versionAdvisory
	}
	return name, out, nil
}
