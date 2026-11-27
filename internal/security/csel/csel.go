// Package csel compiles the portable, bounded content-selector language.
package csel

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Predicate func(format, path string) bool
type token struct {
	value   string
	literal bool
}
type parser struct {
	tokens []token
	index  int
}

func lex(src string) ([]token, error) {
	if !utf8.ValidString(src) || utf8.RuneCountInString(src) > 8192 {
		return nil, fmt.Errorf("expression exceeds 8192 characters or is invalid UTF-8")
	}
	var out []token
	for i := 0; i < len(src); {
		r, w := utf8.DecodeRuneInString(src[i:])
		if unicode.IsSpace(r) {
			i += w
			continue
		}
		if len(out) >= 1024 {
			return nil, fmt.Errorf("expression exceeds 1024 tokens")
		}
		start := i
		switch {
		case r == '\'' || r == '"':
			quote := src[i]
			i++
			var literal strings.Builder
			for i < len(src) && src[i] != quote {
				if src[i] == '\\' {
					i++
					if i == len(src) || src[i] != '\\' {
						return nil, fmt.Errorf("literal backslashes must be escaped at byte %d", i)
					}
				}
				literal.WriteByte(src[i])
				i++
			}
			if i == len(src) {
				return nil, fmt.Errorf("unterminated string at byte %d", start)
			}
			i++
			out = append(out, token{literal.String(), true})
			continue
		case r == '(' || r == ')':
			i++
		case r >= 'a' && r <= 'z':
			for i < len(src) && src[i] >= 'a' && src[i] <= 'z' {
				i++
			}
		default:
			if len(src)-i < 2 {
				return nil, fmt.Errorf("invalid token at byte %d", i)
			}
			switch src[i : i+2] {
			case "==", "!=", "=^", "=~", "&&", "||":
				i += 2
			default:
				return nil, fmt.Errorf("invalid token at byte %d", i)
			}
		}
		out = append(out, token{value: src[start:i]})
	}
	return out, nil
}

func Compile(src string) (Predicate, error) {
	tokens, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := parser{tokens: tokens}
	test, err := p.disjunction(0)
	if err != nil {
		return nil, err
	}
	if p.index != len(p.tokens) {
		return nil, fmt.Errorf("unexpected token %d", p.index+1)
	}
	return func(format, path string) bool { return test(canonicalFormat(format), "/"+strings.TrimLeft(path, "/")) }, nil
}
func (p *parser) accept(values ...string) bool {
	if p.index >= len(p.tokens) || p.tokens[p.index].literal {
		return false
	}
	for _, v := range values {
		if p.tokens[p.index].value == v {
			p.index++
			return true
		}
	}
	return false
}
func (p *parser) disjunction(depth int) (Predicate, error) {
	first, err := p.conjunction(depth)
	if err != nil {
		return nil, err
	}
	var rest []Predicate
	for p.accept("or", "||") {
		child, err := p.conjunction(depth)
		if err != nil {
			return nil, err
		}
		rest = append(rest, child)
	}
	if len(rest) == 0 {
		return first, nil
	}
	return func(f, s string) bool {
		if first(f, s) {
			return true
		}
		for _, fn := range rest {
			if fn(f, s) {
				return true
			}
		}
		return false
	}, nil
}
func (p *parser) conjunction(depth int) (Predicate, error) {
	first, err := p.atom(depth)
	if err != nil {
		return nil, err
	}
	var rest []Predicate
	for p.accept("and", "&&") {
		child, err := p.atom(depth)
		if err != nil {
			return nil, err
		}
		rest = append(rest, child)
	}
	if len(rest) == 0 {
		return first, nil
	}
	return func(f, s string) bool {
		if !first(f, s) {
			return false
		}
		for _, fn := range rest {
			if !fn(f, s) {
				return false
			}
		}
		return true
	}, nil
}
func canonicalFormat(value string) string {
	if value == "maven2" {
		return "maven"
	}
	return value
}
func (p *parser) atom(depth int) (Predicate, error) {
	if p.accept("(") {
		if depth >= 64 {
			return nil, fmt.Errorf("expression exceeds 64 nested groups")
		}
		test, err := p.disjunction(depth + 1)
		if err != nil {
			return nil, err
		}
		if !p.accept(")") {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		return test, nil
	}
	format := p.accept("format")
	if !format && !p.accept("path") {
		return nil, fmt.Errorf("expected format or path at token %d", p.index+1)
	}
	if !p.accept("==", "!=", "=^", "=~") {
		return nil, fmt.Errorf("unsupported comparison at token %d", p.index+1)
	}
	op := p.tokens[p.index-1].value
	if p.index == len(p.tokens) || !p.tokens[p.index].literal {
		return nil, fmt.Errorf("expected quoted literal")
	}
	value := p.tokens[p.index].value
	p.index++
	if format && op != "=~" {
		value = canonicalFormat(value)
	}
	var match func(string) bool
	switch op {
	case "==":
		match = func(s string) bool { return s == value }
	case "!=":
		match = func(s string) bool { return s != value }
	case "=^":
		match = func(s string) bool { return strings.HasPrefix(s, value) }
	case "=~":
		re, err := regexp.Compile("\\A(?:" + value + ")\\z")
		if err != nil {
			return nil, err
		}
		match = re.MatchString
	}
	if format {
		return func(f, _ string) bool { return match(f) }, nil
	}
	return func(_, s string) bool { return match(s) }, nil
}
