package rubygems

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccsert/arka/internal/domain"
)

const maxGemBytes = 512 << 20
const maxGemspecBytes = 2 << 20

var gemName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
var gemVersion = regexp.MustCompile(`^[0-9]+(?:\.[a-zA-Z0-9]+)*(?:-[a-zA-Z0-9]+(?:\.[a-zA-Z0-9]+)*)?$`)
var gemPlatform = regexp.MustCompile(`^[a-zA-Z0-9_]+(?:[.-][a-zA-Z0-9_]+)*$`)
var requirement = regexp.MustCompile(`^(?:>=|<=|!=|~>|=|<|>) [0-9][a-zA-Z0-9.-]*$`)

type dependency struct {
	Name         string   `json:"name"`
	Requirements []string `json:"requirements"`
	Type         string   `json:"type"`
}

type gemspec struct {
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Platform     string       `json:"platform"`
	Summary      string       `json:"summary"`
	Authors      []string     `json:"authors"`
	Dependencies []dependency `json:"dependencies"`
	RequiredRuby []string     `json:"required_ruby_version"`
}

func validName(name string) bool {
	return len(name) <= 200 && name != "." && !strings.Contains(name, "..") && gemName.MatchString(name)
}

func validVersion(version string) bool {
	return len(version) <= 200 && gemVersion.MatchString(version)
}

func validPlatform(platform string) bool {
	return len(platform) <= 100 && gemPlatform.MatchString(platform)
}

func (g gemspec) versionID() string {
	if g.Platform == "" || g.Platform == "ruby" {
		return g.Version
	}
	return g.Version + "-" + g.Platform
}

func (g gemspec) assetPath() string {
	return "gems/" + g.Name + "-" + g.versionID() + ".gem"
}

func readSpec(body io.Reader, verifyArchive bool) (gemspec, error) {
	var spec gemspec
	var haveMetadata, haveData bool
	tr := tar.NewReader(body)
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return gemspec{}, domain.InvalidInput("invalid gem tar archive")
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		switch header.Name {
		case "data.tar.gz":
			haveData = true
		case "metadata.gz":
			if haveMetadata || header.Size > maxGemspecBytes {
				return gemspec{}, domain.InvalidInput("invalid gem metadata entry")
			}
			z, err := gzip.NewReader(tr)
			if err != nil {
				return gemspec{}, domain.InvalidInput("invalid gem metadata gzip")
			}
			spec, err = parseSpec(z)
			z.Close()
			if err != nil {
				return gemspec{}, err
			}
			haveMetadata = true
			if !verifyArchive {
				return spec, nil
			}
		}
	}
	if !haveMetadata || !haveData {
		return gemspec{}, domain.InvalidInput("gem archive requires metadata.gz and data.tar.gz")
	}
	return spec, nil
}

type yamlLine struct {
	indent int
	text   string
}

// RubyGems emits a tagged YAML document. Read its known fields as text and
// ignore unrelated keys and tags without constructing Ruby objects.
func parseSpec(r io.Reader) (gemspec, error) {
	source := &io.LimitedReader{R: r, N: maxGemspecBytes + 1}
	scanner := bufio.NewScanner(source)
	scanner.Buffer(make([]byte, 4096), maxGemspecBytes)
	sections := make(map[string][]yamlLine)
	var key string
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "---") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 && !strings.HasPrefix(trimmed, "- ") {
			if field, value, ok := strings.Cut(trimmed, ":"); ok {
				key = field
				sections[key] = []yamlLine{{0, strings.TrimSpace(value)}}
				continue
			}
		}
		if key != "" {
			sections[key] = append(sections[key], yamlLine{indent, trimmed})
		}
	}
	if scanner.Err() != nil || source.N == 0 {
		return gemspec{}, domain.InvalidInput("invalid or oversized gemspec YAML")
	}
	spec := gemspec{Name: firstScalar(sections["name"]), Platform: firstScalar(sections["platform"]),
		Version: firstScalar(sections["version"]), Summary: firstScalar(sections["summary"])}
	if strings.HasPrefix(spec.Version, "!") {
		spec.Version = nestedVersion(sections["version"][1:])
	}
	spec.Version = strings.Replace(spec.Version, "-", ".pre.", 1)
	if spec.Platform == "" {
		spec.Platform = "ruby"
	}
	if !validName(spec.Name) || !validVersion(spec.Version) || !validPlatform(spec.Platform) {
		return gemspec{}, domain.InvalidInput("invalid name, version or platform in gemspec")
	}
	if lines := sections["summary"]; len(lines) > 1 && strings.HasPrefix(strings.TrimSpace(lines[0].text), "|") {
		words := make([]string, 0, len(lines)-1)
		for _, line := range lines[1:] {
			words = append(words, line.text)
		}
		spec.Summary = strings.Join(words, "\n")
	}
	spec.Authors = parseAuthors(sections["authors"])
	spec.RequiredRuby = parseRequirements(sections["required_ruby_version"])
	spec.Dependencies = parseDependencies(sections["dependencies"])
	return spec, nil
}

func scalar(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if val, err := strconv.Unquote(raw); err == nil {
			return val
		}
	}
	return raw
}

func firstScalar(lines []yamlLine) string {
	if len(lines) > 0 {
		return scalar(lines[0].text)
	}
	return ""
}

func nestedVersion(lines []yamlLine) string {
	for _, line := range lines {
		if value, ok := strings.CutPrefix(line.text, "version:"); ok {
			return scalar(value)
		}
	}
	return ""
}

func parseAuthors(lines []yamlLine) []string {
	var out []string
	for _, line := range lines {
		if raw, ok := strings.CutPrefix(line.text, "- "); ok {
			out = append(out, scalar(raw))
		}
	}
	if len(lines) > 0 {
		raw := lines[0].text
		if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") && raw != "[]" {
			for _, author := range strings.Split(raw[1:len(raw)-1], ",") {
				out = append(out, scalar(author))
			}
		}
	}
	return out
}

func parseRequirements(lines []yamlLine) []string {
	var out []string
	var operator string
	for _, line := range lines {
		if val, ok := strings.CutPrefix(line.text, "- - "); ok {
			operator = scalar(val)
		} else if v, ok := strings.CutPrefix(line.text, "version:"); ok && operator != "" {
			constraint := operator + " " + scalar(v)
			if requirement.MatchString(constraint) {
				out = append(out, constraint)
			}
			operator = ""
		}
	}
	if len(out) == 0 {
		if value := firstScalar(lines); requirement.MatchString(value) {
			out = append(out, value)
		}
	}
	return out
}

func parseDependencies(lines []yamlLine) []dependency {
	var out []dependency
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i].text, "- !ruby/object:Gem::Dependency") {
			continue
		}
		current := dependency{Type: "runtime"}
		base := lines[i].indent
		for end := i + 1; end < len(lines); end++ {
			line := lines[end]
			if line.indent <= base {
				i = end - 1
				break
			}
			i = end
			switch field, value, _ := strings.Cut(line.text, ":"); field {
			case "name":
				if line.indent == base+2 {
					current.Name = scalar(value)
				}
			case "type":
				if scalar(value) == ":development" {
					current.Type = "development"
				}
			case "requirement":
				start := end
				for end+1 < len(lines) && lines[end+1].indent > line.indent {
					end++
				}
				current.Requirements = parseRequirements(lines[start : end+1])
				i = end
			}
		}
		if validName(current.Name) {
			if len(current.Requirements) == 0 {
				current.Requirements = []string{">= 0"}
			}
			out = append(out, current)
		}
	}
	return out
}
