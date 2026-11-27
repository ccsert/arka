package hex

import (
	"bytes"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/ccsert/arka/internal/domain"
)

type pair struct {
	key   string
	value any
}

type terms struct {
	scan  scanner.Scanner
	token rune
	bad   bool
}

func readTerms(raw []byte) (map[string]any, error) {
	p := &terms{}
	p.scan.Init(bytes.NewReader(raw))
	p.scan.Mode = scanner.ScanIdents | scanner.ScanInts | scanner.ScanStrings
	p.scan.Error = func(*scanner.Scanner, string) { p.bad = true }
	p.next()
	result := map[string]any{}
	for p.token != scanner.EOF && !p.bad {
		t, ok := p.value(0).(pair)
		if !ok || !p.take('.') {
			p.bad = true
			break
		}
		if _, exists := result[t.key]; exists {
			p.bad = true
			break
		}
		result[t.key] = t.value
	}
	if p.bad {
		return nil, domain.InvalidInput("invalid Hex metadata.config terms")
	}
	return result, nil
}

func (p *terms) next() {
	p.token = p.scan.Scan()
	for p.token == '%' {
		for c := p.scan.Next(); c != '\n' && c != scanner.EOF; c = p.scan.Next() {
		}
		p.token = p.scan.Scan()
	}
}
func (p *terms) take(want rune) bool {
	if p.token != want {
		p.bad = true
		return false
	}
	p.next()
	return true
}
func (p *terms) quoted() string {
	s, err := strconv.Unquote(p.scan.TokenText())
	if err != nil {
		p.bad = true
	}
	p.next()
	return s
}

func (p *terms) binary() string {
	p.next()
	if !p.take('<') {
		return ""
	}
	var out strings.Builder
	for p.token != '>' && !p.bad {
		switch p.token {
		case scanner.String:
			out.WriteString(p.quoted())
			if p.token == '/' {
				p.next()
				if p.token != scanner.Ident || p.scan.TokenText() != "utf8" {
					p.bad = true
				}
				p.next()
			}
		case scanner.Int:
			n, err := strconv.ParseUint(p.scan.TokenText(), 10, 8)
			if err != nil {
				p.bad = true
			}
			out.WriteByte(byte(n))
			p.next()
		default:
			p.bad = true
		}
		if p.token != '>' && !p.take(',') {
			return ""
		}
	}
	p.take('>')
	p.take('>')
	return out.String()
}

func (p *terms) value(depth int) any {
	if depth > 32 || p.bad {
		p.bad = true
		return nil
	}
	switch p.token {
	case '<':
		return p.binary()
	case scanner.String:
		return p.quoted()
	case scanner.Ident:
		raw := p.scan.TokenText()
		p.next()
		switch raw {
		case "true":
			return true
		case "false":
			return false
		case "nil", "undefined":
			return nil
		}
		return raw
	case scanner.Int:
		raw := p.scan.TokenText()
		p.next()
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			p.bad = true
		}
		return n
	case '{':
		p.next()
		key, ok := p.value(depth + 1).(string)
		if !ok || !p.take(',') {
			p.bad = true
			return nil
		}
		value := p.value(depth + 1)
		p.take('}')
		return pair{key, value}
	case '[':
		return p.list(depth + 1)
	default:
		p.bad = true
		return nil
	}
}

func (p *terms) list(depth int) any {
	p.next()
	items := []any{}
	for p.token != ']' && !p.bad {
		items = append(items, p.value(depth))
		if p.token != ']' && !p.take(',') {
			return nil
		}
	}
	p.take(']')
	if len(items) == 0 {
		return items
	}
	result := map[string]any{}
	for _, item := range items {
		kv, ok := item.(pair)
		if !ok {
			for _, other := range items {
				if _, mixed := other.(pair); mixed {
					p.bad = true
				}
			}
			return items
		}
		if _, duplicate := result[kv.key]; duplicate {
			p.bad = true
		}
		result[kv.key] = kv.value
	}
	return result
}
