package rubygems

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"strings"
)

type legacySpec struct {
	name, version, platform string
}

type marshalWriter struct {
	bytes.Buffer
	symbols map[string]int
}

func (w *marshalWriter) number(n int) {
	switch {
	case n == 0:
		w.WriteByte(0)
	case n < 123:
		w.WriteByte(byte(n + 5))
	default:
		var raw [4]byte
		i := 0
		for n != 0 {
			raw[i] = byte(n)
			n >>= 8
			i++
		}
		w.WriteByte(byte(i))
		w.Write(raw[:i])
	}
}

func (w *marshalWriter) symbol(name string) {
	if i, ok := w.symbols[name]; ok {
		w.WriteByte(';')
		w.number(i)
		return
	}
	w.symbols[name] = len(w.symbols)
	w.WriteByte(':')
	w.number(len(name))
	w.WriteString(name)
}

func (w *marshalWriter) str(value string) {
	w.WriteString("I\"")
	w.number(len(value))
	w.WriteString(value)
	w.number(1)
	w.symbol("E")
	w.WriteByte('T')
}

func encodeSpecs(specs []legacySpec) ([]byte, error) {
	w := &marshalWriter{symbols: make(map[string]int)}
	w.Write([]byte{4, 8, '['})
	w.number(len(specs))
	for _, spec := range specs {
		w.WriteByte('[')
		w.number(3)
		w.str(spec.name)
		w.WriteByte('U')
		w.symbol("Gem::Version")
		w.WriteByte('[')
		w.number(1)
		w.str(spec.version)
		w.str(spec.platform)
	}
	var out bytes.Buffer
	z := gzip.NewWriter(&out)
	if _, err := z.Write(w.Bytes()); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (w *marshalWriter) gemVersion(version string) {
	w.WriteByte('U')
	w.symbol("Gem::Version")
	w.WriteByte('[')
	w.number(1)
	w.str(version)
}

func (w *marshalWriter) gemRequirement(reqs []string) {
	if len(reqs) == 0 {
		reqs = []string{">= 0"}
	}
	w.WriteByte('U')
	w.symbol("Gem::Requirement")
	w.WriteByte('[')
	w.number(1)
	w.WriteByte('[')
	w.number(len(reqs))
	for _, r := range reqs {
		op, ver, ok := strings.Cut(strings.TrimSpace(r), " ")
		if !ok || op == "" || ver == "" {
			op, ver = ">=", "0"
		}
		w.WriteByte('[')
		w.number(2)
		w.str(op)
		w.gemVersion(ver)
	}
}

func (w *marshalWriter) gemDependency(dep dependency) {
	depType := dep.Type
	if depType == "" {
		depType = "runtime"
	}
	w.WriteByte('o')
	w.symbol("Gem::Dependency")
	w.number(5)
	w.symbol("@name")
	w.str(dep.Name)
	w.symbol("@requirement")
	w.gemRequirement(dep.Requirements)
	w.symbol("@type")
	w.symbol(depType)
	w.symbol("@prerelease")
	w.WriteByte('F')
	w.symbol("@version_requirements")
	w.gemRequirement(dep.Requirements)
}

// encodeQuickGemspec produces a zlib-compressed Ruby Marshal 4.8 Gem::Specification
// payload matching RubyGems quick/Marshal.4.8/{full_name}.gemspec.rz expectations.
func encodeQuickGemspec(spec gemspec) ([]byte, error) {
	platform := spec.Platform
	if platform == "" {
		platform = "ruby"
	}
	inner := &marshalWriter{symbols: make(map[string]int)}
	inner.Write([]byte{4, 8, '['})
	inner.number(19)
	inner.str("3.0.3")                    // 0: rubygems_version
	inner.WriteByte('i')                  // 1: specification_version (4)
	inner.number(4)                       //
	inner.str(spec.Name)                  // 2: name
	inner.gemVersion(spec.Version)        // 3: version
	inner.WriteByte('I')                  // 4: date (Time.utc(2024, 1, 1))
	inner.WriteByte('u')                  //
	inner.symbol("Time")                  //
	inner.number(8)                       //
	inner.Write([]byte{0x20, 0x00, 0x1F, 0xC0, 0x00, 0x00, 0x00, 0x00})
	inner.number(1)
	inner.symbol("zone")
	inner.str("UTC")
	inner.str(spec.Summary)               // 5: summary
	inner.gemRequirement(spec.RequiredRuby) // 6: required_ruby_version
	inner.gemRequirement([]string{">= 0"}) // 7: required_rubygems_version
	inner.str(platform)                   // 8: original_platform
	inner.WriteByte('[')                  // 9: dependencies
	inner.number(len(spec.Dependencies))
	for _, dep := range spec.Dependencies {
		inner.gemDependency(dep)
	}
	inner.str("")                         // 10: rubyforge_project
	inner.WriteByte('0')                  // 11: email (nil)
	inner.WriteByte('[')                  // 12: authors
	inner.number(len(spec.Authors))
	for _, author := range spec.Authors {
		inner.str(author)
	}
	inner.WriteByte('0')                  // 13: description (nil)
	inner.WriteByte('0')                  // 14: homepage (nil)
	inner.WriteByte('T')                  // 15: has_rdoc (true)
	inner.str(platform)                   // 16: new_platform
	inner.WriteByte('[')                  // 17: licenses ([])
	inner.number(0)
	inner.WriteByte('{')                  // 18: metadata ({})
	inner.number(0)

	innerBytes := inner.Bytes()
	outer := &marshalWriter{symbols: make(map[string]int)}
	outer.Write([]byte{4, 8, 'u'})
	outer.symbol("Gem::Specification")
	outer.number(len(innerBytes))
	outer.Write(innerBytes)

	var out bytes.Buffer
	zw := zlib.NewWriter(&out)
	if _, err := zw.Write(outer.Bytes()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type marshalSymbol string
type marshalVersion string

type marshalReader struct {
	bytes.Reader
	symbols []marshalSymbol
	objects []any
}

func (r *marshalReader) number() (int, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	signed := int8(b)
	switch {
	case signed == 0:
		return 0, nil
	case signed > 4:
		return int(signed) - 5, nil
	case signed < 0:
		return 0, fmt.Errorf("negative length or reference in Ruby specs")
	}
	n := 0
	for i := int8(0); i < signed; i++ {
		part, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n |= int(part) << (8 * i)
	}
	return n, nil
}

func (r *marshalReader) text() (string, error) {
	n, err := r.number()
	if err != nil || n > r.Len() {
		return "", fmt.Errorf("invalid Ruby specs string length")
	}
	raw := make([]byte, n)
	_, err = io.ReadFull(r, raw)
	return string(raw), err
}

func (r *marshalReader) value(depth int) (any, error) {
	if depth > 12 {
		return nil, fmt.Errorf("Ruby specs nesting too deep")
	}
	tag, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	switch tag {
	case ':':
		raw, err := r.text()
		if err != nil {
			return nil, err
		}
		symbol := marshalSymbol(raw)
		r.symbols = append(r.symbols, symbol)
		return symbol, nil
	case ';':
		i, err := r.number()
		if err != nil || i >= len(r.symbols) {
			return nil, fmt.Errorf("invalid Ruby specs symbol reference")
		}
		return r.symbols[i], nil
	case '@':
		i, err := r.number()
		if err != nil || i >= len(r.objects) || r.objects[i] == nil {
			return nil, fmt.Errorf("invalid Ruby specs object reference")
		}
		return r.objects[i], nil
	case '"':
		raw, err := r.text()
		r.objects = append(r.objects, raw)
		return raw, err
	case '[':
		n, err := r.number()
		if err != nil || n > r.Len() || n > 2_000_000 {
			return nil, fmt.Errorf("invalid Ruby specs array length")
		}
		index := len(r.objects)
		r.objects = append(r.objects, nil)
		values := make([]any, n)
		for i := range values {
			if values[i], err = r.value(depth + 1); err != nil {
				return nil, err
			}
		}
		r.objects[index] = values
		return values, nil
	case 'I':
		value, err := r.value(depth + 1)
		if err != nil {
			return nil, err
		}
		n, err := r.number()
		if err != nil || n > 16 {
			return nil, fmt.Errorf("invalid Ruby specs instance variables")
		}
		for range 2 * n {
			if _, err := r.value(depth + 1); err != nil {
				return nil, err
			}
		}
		return value, nil
	case 'U':
		class, err := r.value(depth + 1)
		if err != nil || class != marshalSymbol("Gem::Version") {
			return nil, fmt.Errorf("unsupported Ruby specs class")
		}
		index := len(r.objects)
		r.objects = append(r.objects, nil)
		data, err := r.value(depth + 1)
		list, ok := data.([]any)
		if err != nil || !ok || len(list) != 1 {
			return nil, fmt.Errorf("invalid Ruby specs version record")
		}
		version, ok := list[0].(string)
		if !ok {
			return nil, fmt.Errorf("invalid Ruby specs version field")
		}
		r.objects[index] = marshalVersion(version)
		return r.objects[index], nil
	case 'T', 'F', '0':
		return tag, nil
	default:
		return nil, fmt.Errorf("unsupported Ruby specs tag %q", tag)
	}
}

func decodeSpecs(raw []byte) ([]legacySpec, error) {
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	const limit = 128 << 20
	data, err := io.ReadAll(io.LimitReader(z, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit || len(data) < 3 || data[0] != 4 || data[1] != 8 {
		return nil, fmt.Errorf("invalid Ruby Marshal 4.8 specs")
	}
	r := marshalReader{Reader: *bytes.NewReader(data[2:])}
	value, err := r.value(0)
	list, ok := value.([]any)
	if err != nil || !ok || r.Len() != 0 {
		return nil, fmt.Errorf("invalid Ruby specs root: %v", err)
	}
	out := make([]legacySpec, 0, len(list))
	for _, value := range list {
		tuple, ok := value.([]any)
		if !ok || len(tuple) != 3 {
			return nil, fmt.Errorf("invalid Ruby specs tuple")
		}
		name, nameOK := tuple[0].(string)
		version, versionOK := tuple[1].(marshalVersion)
		platform, platformOK := tuple[2].(string)
		if !nameOK || !versionOK || !platformOK {
			return nil, fmt.Errorf("invalid Ruby specs tuple fields")
		}
		if platform == "" {
			platform = "ruby"
		}
		if validName(name) && validVersion(string(version)) && validPlatform(platform) {
			out = append(out, legacySpec{name, string(version), platform})
		}
	}
	return out, nil
}
