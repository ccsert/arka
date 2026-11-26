package ldapclient

import (
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

var errFilter = errors.New("invalid or unsupported LDAP search filter")

// EscapeFilter encodes an assertion value as required by RFC 4515.
func EscapeFilter(s string) string {
	var out strings.Builder
	const digits = "0123456789abcdef"
	escape := func(b byte) {
		out.WriteByte('\\')
		out.WriteByte(digits[b>>4])
		out.WriteByte(digits[b&15])
	}
	for i := 0; i < len(s); {
		r, width := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && width == 1:
			escape(s[i])
		case strings.ContainsRune("\x00*()\\", r):
			escape(s[i])
		default:
			out.WriteString(s[i : i+width])
		}
		i += width
	}
	return out.String()
}

type filterParser struct {
	rest  string
	value func(attribute string) string
}

func encodeFilter(filter string, value func(string) string) ([]byte, error) {
	if len(filter) > 8192 {
		return nil, errFilter
	}
	p := filterParser{rest: filter, value: value}
	out, err := p.parse(0)
	if err != nil || p.rest != "" {
		return nil, errFilter
	}
	return out, nil
}

func (p *filterParser) parse(depth int) ([]byte, error) {
	if depth >= maxDepth || !strings.HasPrefix(p.rest, "(") || len(p.rest) < 3 {
		return nil, errFilter
	}
	p.rest = p.rest[1:]
	var encoded []byte
	switch p.rest[0] {
	case '&', '|', '!':
		op := p.rest[0]
		tag := map[byte]byte{'&': 0xa0, '|': 0xa1, '!': 0xa2}[op]
		p.rest = p.rest[1:]
		var children [][]byte
		for strings.HasPrefix(p.rest, "(") {
			child, err := p.parse(depth + 1)
			if err != nil {
				return nil, err
			}
			children = append(children, child)
		}
		if len(children) == 0 || (op == '!' && len(children) != 1) {
			return nil, errFilter
		}
		encoded = tlv(tag, children...)
	default:
		end := strings.IndexByte(p.rest, ')')
		if end < 0 {
			return nil, errFilter
		}
		attr, raw, ok := strings.Cut(p.rest[:end], "=")
		if !ok || !validAttribute(attr) || strings.ContainsAny(raw, "(\x00") {
			return nil, errFilter
		}
		if p.value != nil {
			raw = strings.ReplaceAll(raw, "%s", EscapeFilter(p.value(attr)))
		}
		var err error
		encoded, err = assertion(attr, raw)
		if err != nil {
			return nil, err
		}
		p.rest = p.rest[end:]
	}
	if !strings.HasPrefix(p.rest, ")") {
		return nil, errFilter
	}
	p.rest = p.rest[1:]
	return encoded, nil
}

func validAttribute(attr string) bool {
	if attr == "" {
		return false
	}
	for _, c := range attr {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-' || c == '.' || c == ';') {
			return false
		}
	}
	return true
}

func assertion(attr, raw string) ([]byte, error) {
	if raw == "*" {
		return tlv(0x87, []byte(attr)), nil
	}
	parts := strings.Split(raw, "*")
	var values [][]byte
	for i, part := range parts {
		var value []byte
		for j := 0; j < len(part); j++ {
			if part[j] != '\\' {
				value = append(value, part[j])
				continue
			}
			if j+2 >= len(part) {
				return nil, errFilter
			}
			var b [1]byte
			if _, err := hex.Decode(b[:], []byte(part[j+1:j+3])); err != nil {
				return nil, errFilter
			}
			value = append(value, b[0])
			j += 2
		}
		if len(parts) == 1 {
			return tlv(0xa3, octet(attr), tlv(0x04, value)), nil
		}
		if len(value) == 0 {
			continue
		}
		tag := byte(0x81)
		if i == 0 {
			tag = 0x80
		} else if i == len(parts)-1 {
			tag = 0x82
		}
		values = append(values, tlv(tag, value))
	}
	if len(values) == 0 {
		return nil, errFilter
	}
	return tlv(0xa4, octet(attr), tlv(0x30, values...)), nil
}
