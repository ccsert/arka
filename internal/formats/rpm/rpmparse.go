package rpm

import (
	"bytes"
	"encoding/binary"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

var (
	rpmName = regexp.MustCompile(`^[A-Za-z0-9_+][A-Za-z0-9_+.-]*$`)
	rpmPart = regexp.MustCompile(`^[A-Za-z0-9_+~^][A-Za-z0-9_+.~^]*$`)
	rpmArch = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
)

type packageInfo struct {
	Name, Version, Release, Arch string
	Epoch                        uint64
	Summary, Description         string
	License, Group, URL          string
	Vendor, Packager, BuildHost  string
	SourceRPM                    string
	InstalledSize, ArchiveSize   uint64
	BuildTime                    uint64
	HeaderStart, HeaderEnd       int64
	Files                        []rpmFile
	Provides, Requires           []relation
	Conflicts, Obsoletes         []relation
	Changelogs                   []changelog
}

func (m packageInfo) valid() bool {
	return rpmName.MatchString(m.Name) && rpmPart.MatchString(m.Version) &&
		rpmPart.MatchString(m.Release) && rpmArch.MatchString(m.Arch)
}

func filenameInfo(filename string) packageInfo {
	stem, ok := strings.CutSuffix(path.Base(filename), ".rpm")
	if !ok {
		return packageInfo{}
	}
	archAt := strings.LastIndexByte(stem, '.')
	if archAt < 0 {
		return packageInfo{}
	}
	nvr, arch := stem[:archAt], stem[archAt+1:]
	releaseAt := strings.LastIndexByte(nvr, '-')
	if releaseAt < 0 {
		return packageInfo{}
	}
	nv, release := nvr[:releaseAt], nvr[releaseAt+1:]
	versionAt := strings.LastIndexByte(nv, '-')
	if versionAt < 0 {
		return packageInfo{}
	}
	return packageInfo{Name: nv[:versionAt], Version: nv[versionAt+1:], Release: release, Arch: arch}
}

type indexEntry struct {
	kind, offset, count uint32
}

type rpmHeader struct {
	index map[uint32]indexEntry
	data  []byte
	size  int64
}

func readHeader(r io.Reader) (rpmHeader, error) {
	var header [16]byte
	if _, err := io.ReadFull(r, header[:]); err != nil || binary.BigEndian.Uint32(header[:4]) != 0x8eade801 {
		return rpmHeader{}, domain.InvalidInput("invalid RPM header magic")
	}
	count := binary.BigEndian.Uint32(header[8:12])
	size := binary.BigEndian.Uint32(header[12:16])
	if count > 65536 || size > 32<<20 {
		return rpmHeader{}, domain.InvalidInput("oversized RPM header")
	}
	table := make([]byte, int(count)*16)
	data := make([]byte, int(size))
	if _, err := io.ReadFull(r, table); err != nil {
		return rpmHeader{}, domain.InvalidInput("truncated RPM index")
	}
	if _, err := io.ReadFull(r, data); err != nil {
		return rpmHeader{}, domain.InvalidInput("truncated RPM header store")
	}
	out := rpmHeader{index: make(map[uint32]indexEntry, count), data: data, size: int64(16 + len(table) + len(data))}
	for i := 0; i < len(table); i += 16 {
		tag := binary.BigEndian.Uint32(table[i:])
		entry := indexEntry{binary.BigEndian.Uint32(table[i+4:]), binary.BigEndian.Uint32(table[i+8:]), binary.BigEndian.Uint32(table[i+12:])}
		if entry.offset > size {
			return rpmHeader{}, domain.InvalidInput("invalid RPM header offset")
		}
		out.index[tag] = entry
	}
	return out, nil
}

func (h rpmHeader) strings(tag uint32) []string {
	entry, ok := h.index[tag]
	if !ok || (entry.kind != 6 && entry.kind != 8 && entry.kind != 9) || entry.count == 0 {
		return nil
	}
	count := entry.count
	if entry.kind == 6 || entry.kind == 9 {
		count = 1
	}
	raw := h.data[entry.offset:]
	if int(count) > len(raw) || count > 1<<20 {
		return nil
	}
	values := make([]string, 0, count)
	for range count {
		i := bytes.IndexByte(raw, 0)
		if i < 0 {
			return nil
		}
		values = append(values, string(raw[:i]))
		raw = raw[i+1:]
	}
	return values
}

func (h rpmHeader) text(tag uint32) string {
	if values := h.strings(tag); len(values) > 0 {
		return values[0]
	}
	return ""
}

func (h rpmHeader) numbers(tag uint32) []uint64 {
	entry, ok := h.index[tag]
	if !ok || entry.kind < 3 || entry.kind > 5 {
		return nil
	}
	width := 1 << (entry.kind - 2)
	raw := h.data[entry.offset:]
	if int(entry.count) > len(raw)/width || entry.count > 1<<20 {
		return nil
	}
	values := make([]uint64, entry.count)
	for i := range values {
		switch width {
		case 2:
			values[i] = uint64(binary.BigEndian.Uint16(raw))
		case 4:
			values[i] = uint64(binary.BigEndian.Uint32(raw))
		case 8:
			values[i] = binary.BigEndian.Uint64(raw)
		}
		raw = raw[width:]
	}
	return values
}

func (h rpmHeader) number(tag uint32) uint64 {
	if values := h.numbers(tag); len(values) > 0 {
		return values[0]
	}
	return 0
}

func readRPM(r io.Reader, filename string) (packageInfo, error) {
	var lead [96]byte
	if _, err := io.ReadFull(r, lead[:]); err != nil || binary.BigEndian.Uint32(lead[:4]) != 0xedabeedb {
		return packageInfo{}, domain.InvalidInput("invalid RPM lead")
	}
	signature, err := readHeader(r)
	if err != nil {
		return packageInfo{}, err
	}
	padding := (8 - signature.size%8) % 8
	if _, err := io.CopyN(io.Discard, r, padding); err != nil {
		return packageInfo{}, domain.InvalidInput("truncated RPM signature padding")
	}
	header, err := readHeader(r)
	if err != nil {
		return packageInfo{}, err
	}
	m := filenameInfo(filename)
	set := func(target *string, tag uint32) {
		if value := header.text(tag); value != "" {
			*target = value
		}
	}
	set(&m.Name, 1000)
	set(&m.Version, 1001)
	set(&m.Release, 1002)
	set(&m.Arch, 1022)
	if !m.valid() {
		return packageInfo{}, domain.InvalidInput("missing or invalid RPM name, version, release or arch")
	}
	m.Epoch, m.Summary, m.Description = header.number(1003), header.text(1004), header.text(1005)
	m.InstalledSize, m.License, m.Group = header.number(1009), header.text(1014), header.text(1016)
	if size := header.number(5009); size > 0 {
		m.InstalledSize = size
	}
	m.URL, m.BuildTime, m.ArchiveSize = header.text(1020), header.number(1006), header.number(1046)
	if m.ArchiveSize == 0 {
		m.ArchiveSize = signature.number(1007)
	}
	m.Vendor, m.Packager, m.BuildHost, m.SourceRPM = header.text(1011), header.text(1015), header.text(1007), header.text(1044)
	m.HeaderStart = int64(len(lead)) + signature.size + padding
	m.HeaderEnd = m.HeaderStart + header.size
	m.Files = header.files()
	m.Changelogs = header.changelogs()
	m.Provides = header.relations(1047, 1112, 1113)
	m.Requires = header.relations(1049, 1048, 1050)
	m.Conflicts = header.relations(1054, 1053, 1055)
	m.Obsoletes = header.relations(1090, 1114, 1115)
	return m, nil
}

func (h rpmHeader) files() []rpmFile {
	dirs, names := h.strings(1118), h.strings(1117)
	index, modes, flags := h.numbers(1116), h.numbers(1030), h.numbers(1037)
	if len(names) == 0 {
		names = h.strings(1027)
	} else if len(index) != len(names) {
		return nil
	}
	out := make([]rpmFile, 0, len(names))
	for i, name := range names {
		if len(index) == len(names) {
			if index[i] >= uint64(len(dirs)) {
				continue
			}
			name = dirs[index[i]] + name
		}
		if !strings.HasPrefix(name, "/") {
			continue
		}
		file := rpmFile{Path: name}
		if i < len(modes) && modes[i]&0170000 == 0040000 {
			file.Type = "dir"
		}
		if i < len(flags) && flags[i]&64 != 0 {
			file.Type = "ghost"
		}
		out = append(out, file)
	}
	return out
}

func (h rpmHeader) changelogs() []changelog {
	dates, authors, entries := h.numbers(1080), h.strings(1081), h.strings(1082)
	count := min(len(dates), len(authors), len(entries))
	out := make([]changelog, 0, count)
	for i := range count {
		out = append(out, changelog{Author: authors[i], Date: int64(dates[i]), Text: entries[i]})
	}
	return out
}

func (h rpmHeader) relations(nameTag, flagsTag, versionTag uint32) []relation {
	names, flags, versions := h.strings(nameTag), h.numbers(flagsTag), h.strings(versionTag)
	out := make([]relation, 0, len(names))
	for i, name := range names {
		r := relation{Name: name}
		if i < len(flags) {
			switch flags[i] & 14 {
			case 2:
				r.Flags = "LT"
			case 4:
				r.Flags = "GT"
			case 8:
				r.Flags = "EQ"
			case 10:
				r.Flags = "LE"
			case 12:
				r.Flags = "GE"
			}
			if flags[i]&((1<<6)|(1<<9)|(1<<10)) != 0 {
				r.Pre = "1"
			}
		}
		if i < len(versions) && versions[i] != "" && r.Flags != "" {
			evr := versions[i]
			r.Epoch = "0"
			if epoch, rest, ok := strings.Cut(evr, ":"); ok {
				r.Epoch, evr = epoch, rest
			}
			r.Version, r.Release, _ = strings.Cut(evr, "-")
		}
		out = append(out, r)
	}
	return out
}

func (m packageInfo) evr() rpmVersion {
	return rpmVersion{Epoch: strconv.FormatUint(m.Epoch, 10), Version: m.Version, Release: m.Release}
}
