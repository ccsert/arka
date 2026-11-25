package rpm

import (
	"encoding/xml"
	"strconv"
)

const (
	repoNS      = "http://linux.duke.edu/metadata/repo"
	commonNS    = "http://linux.duke.edu/metadata/common"
	filelistsNS = "http://linux.duke.edu/metadata/filelists"
	otherNS     = "http://linux.duke.edu/metadata/other"
	rpmNS       = "http://linux.duke.edu/metadata/rpm"
)

type checksum struct {
	Type  string `xml:"type,attr"`
	PkgID string `xml:"pkgid,attr,omitempty"`
	Value string `xml:",chardata"`
}

type location struct {
	Href string `xml:"href,attr"`
}

type repoData struct {
	Type         string   `xml:"type,attr"`
	Checksum     checksum `xml:"checksum"`
	OpenChecksum checksum `xml:"open-checksum"`
	Location     location `xml:"location"`
	Timestamp    int64    `xml:"timestamp"`
	Size         int      `xml:"size"`
	OpenSize     int      `xml:"open-size"`
}

type repoMD struct {
	XMLName  xml.Name   `xml:"repomd"`
	NS       string     `xml:"xmlns,attr,omitempty"`
	Revision string     `xml:"revision"`
	Data     []repoData `xml:"data"`
}

type rpmVersion struct {
	Epoch   string `xml:"epoch,attr"`
	Version string `xml:"ver,attr"`
	Release string `xml:"rel,attr"`
}

type rpmTime struct {
	File  int64  `xml:"file,attr"`
	Build uint64 `xml:"build,attr"`
}

type rpmSize struct {
	Package   int64  `xml:"package,attr"`
	Installed uint64 `xml:"installed,attr"`
	Archive   uint64 `xml:"archive,attr"`
}

type headerRange struct {
	Start int64 `xml:"start,attr"`
	End   int64 `xml:"end,attr"`
}

type relation struct {
	Name    string `xml:"name,attr"`
	Flags   string `xml:"flags,attr,omitempty"`
	Epoch   string `xml:"epoch,attr,omitempty"`
	Version string `xml:"ver,attr,omitempty"`
	Release string `xml:"rel,attr,omitempty"`
	Pre     string `xml:"pre,attr,omitempty"`
}

type rpmFile struct {
	Type string `xml:"type,attr,omitempty"`
	Path string `xml:",chardata"`
}

type rpmFormat struct {
	License     string      `xml:"license"`
	Vendor      string      `xml:"vendor"`
	Group       string      `xml:"group"`
	BuildHost   string      `xml:"buildhost"`
	SourceRPM   string      `xml:"sourcerpm"`
	HeaderRange headerRange `xml:"header-range"`
	Provides    []relation  `xml:"provides>entry"`
	Requires    []relation  `xml:"requires>entry"`
	Conflicts   []relation  `xml:"conflicts>entry"`
	Obsoletes   []relation  `xml:"obsoletes>entry"`
	Files       []rpmFile   `xml:"file"`
}

func (f rpmFormat) MarshalXML(enc *xml.Encoder, start xml.StartElement) error {
	// Use the conventional rpm prefix on the format fields, while decoding by local name.
	wire := struct {
		License     string      `xml:"rpm:license"`
		Vendor      string      `xml:"rpm:vendor"`
		Group       string      `xml:"rpm:group"`
		BuildHost   string      `xml:"rpm:buildhost"`
		SourceRPM   string      `xml:"rpm:sourcerpm"`
		HeaderRange headerRange `xml:"rpm:header-range"`
		Provides    []relation  `xml:"rpm:provides>rpm:entry,omitempty"`
		Requires    []relation  `xml:"rpm:requires>rpm:entry,omitempty"`
		Conflicts   []relation  `xml:"rpm:conflicts>rpm:entry,omitempty"`
		Obsoletes   []relation  `xml:"rpm:obsoletes>rpm:entry,omitempty"`
		Files       []rpmFile   `xml:"file"`
	}(f)
	return enc.EncodeElement(wire, start)
}

type primaryPackage struct {
	Type        string     `xml:"type,attr"`
	Name        string     `xml:"name"`
	Arch        string     `xml:"arch"`
	Version     rpmVersion `xml:"version"`
	Checksum    checksum   `xml:"checksum"`
	Summary     string     `xml:"summary"`
	Description string     `xml:"description"`
	Packager    string     `xml:"packager"`
	URL         string     `xml:"url"`
	Time        rpmTime    `xml:"time"`
	Size        rpmSize    `xml:"size"`
	Location    location   `xml:"location"`
	Format      rpmFormat  `xml:"format"`
}

type primaryDoc struct {
	XMLName  xml.Name         `xml:"metadata"`
	NS       string           `xml:"xmlns,attr,omitempty"`
	RPMNS    string           `xml:"xmlns:rpm,attr,omitempty"`
	Count    int              `xml:"packages,attr"`
	Packages []primaryPackage `xml:"package"`
}

type packageRef struct {
	ID      string     `xml:"pkgid,attr"`
	Name    string     `xml:"name,attr"`
	Arch    string     `xml:"arch,attr"`
	Version rpmVersion `xml:"version"`
}

func (p primaryPackage) ref() packageRef {
	return packageRef{p.Checksum.Value, p.Name, p.Arch, p.Version}
}

type filelistPackage struct {
	packageRef
	Files []rpmFile `xml:"file"`
}

type filelistsDoc struct {
	XMLName  xml.Name          `xml:"filelists"`
	NS       string            `xml:"xmlns,attr,omitempty"`
	Count    int               `xml:"packages,attr"`
	Packages []filelistPackage `xml:"package"`
}

type changelog struct {
	Author string `xml:"author,attr"`
	Date   int64  `xml:"date,attr"`
	Text   string `xml:",chardata"`
}

type otherPackage struct {
	packageRef
	Changelogs []changelog `xml:"changelog"`
}

type otherDoc struct {
	XMLName  xml.Name       `xml:"otherdata"`
	NS       string         `xml:"xmlns,attr,omitempty"`
	Count    int            `xml:"packages,attr"`
	Packages []otherPackage `xml:"package"`
}

type packageRecord struct {
	primary primaryPackage
	files   filelistPackage
	other   otherPackage
}

func packageKey(p primaryPackage) [5]string {
	epoch, _ := strconv.ParseUint(p.Version.Epoch, 10, 64)
	return [5]string{p.Name, p.Arch, strconv.FormatUint(epoch, 10), p.Version.Version, p.Version.Release}
}
