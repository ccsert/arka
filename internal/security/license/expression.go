// Package license normalizes and evaluates SPDX 2.3 license expressions.
package license

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
)

// Identifier/name pairs and exception identifiers from SPDX License List v3.26.0.
// https://github.com/spdx/license-list-data/tree/v3.26.0/json
//
//go:embed spdx_licenses.txt
var licenseData string

//go:embed spdx_exceptions.txt
var exceptionData string

var ids, names = licenseIndexes(licenseData)
var exceptions = func() map[string]string {
	out := make(map[string]string)
	for id := range strings.FieldsSeq(exceptionData) {
		out[strings.ToLower(id)] = id
	}
	return out
}()

func licenseIndexes(data string) (map[string]string, map[string]string) {
	ids, names := make(map[string]string), make(map[string]string)
	for line := range strings.SplitSeq(strings.TrimSpace(data), "\n") {
		id, name, _ := strings.Cut(line, "|")
		ids[strings.ToLower(id)] = id
		key := strings.ToLower(name)
		if _, exists := names[key]; exists {
			names[key] = "" // An ambiguous display name must not imply a license.
		} else {
			names[key] = id
		}
	}
	return ids, names
}

var reference = regexp.MustCompile(`^(?:(documentref-)([a-z0-9.-]+):)?licenseref-([a-z0-9.-]+)$`)
var delimiters = strings.NewReplacer("(", " ( ", ")", " ) ")

// SPDX deprecated these combined identifiers in favor of explicit WITH terms.
var deprecatedTerms = map[string][2]string{
	"gpl-2.0-with-autoconf-exception":  {"GPL-2.0-only", "Autoconf-exception-2.0"},
	"gpl-2.0-with-bison-exception":     {"GPL-2.0-only", "Bison-exception-2.2"},
	"gpl-2.0-with-classpath-exception": {"GPL-2.0-only", "Classpath-exception-2.0"},
	"gpl-2.0-with-font-exception":      {"GPL-2.0-only", "Font-exception-2.0"},
	"gpl-2.0-with-gcc-exception":       {"GPL-2.0-only", "GCC-exception-2.0"},
	"gpl-3.0-with-autoconf-exception":  {"GPL-3.0-only", "Autoconf-exception-3.0"},
	"gpl-3.0-with-gcc-exception":       {"GPL-3.0-only", "GCC-exception-3.1"},
}

type operator uint8

const (
	disjunction operator = iota + 1
	conjunction
	term
)

type expression struct {
	operator        operator
	base, exception string
	left, right     *expression
}

func (e *expression) String() string { return e.format(0) }

func (e *expression) format(parent operator) string {
	if e.operator == term {
		if e.exception == "" {
			return e.base
		}
		return e.base + " WITH " + e.exception
	}
	op := " AND "
	if e.operator == disjunction {
		op = " OR "
	}
	out := e.left.format(e.operator) + op + e.right.format(e.operator)
	if parent > e.operator {
		return "(" + out + ")"
	}
	return out
}

type parser struct {
	tokens []string
}

func parse(raw string) (*expression, error) {
	// Bound parser depth and string expansion for untrusted SBOM values.
	if len(raw) > 4096 {
		return nil, fmt.Errorf("SPDX expression is too long")
	}
	p := parser{tokens: strings.Fields(delimiters.Replace(raw))}
	if len(p.tokens) > 512 {
		return nil, fmt.Errorf("too many SPDX expression tokens")
	}
	node := p.binary(disjunction)
	if node == nil || len(p.tokens) != 0 {
		return nil, fmt.Errorf("invalid SPDX license expression")
	}
	return node, nil
}

func Normalize(raw string) (string, error) {
	node, err := parse(raw)
	if err != nil {
		return "", err
	}
	return node.String(), nil
}

func NormalizeTerm(raw string) (string, error) {
	node, err := parse(raw)
	if err != nil || node.operator != term {
		return "", fmt.Errorf("expected a license identifier or an SPDX WITH term")
	}
	return node.String(), nil
}

func (p *parser) take() string {
	if len(p.tokens) == 0 {
		return ""
	}
	t := p.tokens[0]
	p.tokens = p.tokens[1:]
	return t
}

func (p *parser) consume(token string) bool {
	if len(p.tokens) == 0 || !strings.EqualFold(p.tokens[0], token) {
		return false
	}
	p.take()
	return true
}

func (p *parser) binary(level operator) *expression {
	if level == term {
		return p.atom()
	}
	token := "OR"
	if level == conjunction {
		token = "AND"
	}
	left := p.binary(level + 1)
	for left != nil && p.consume(token) {
		right := p.binary(level + 1)
		if right == nil {
			return nil
		}
		left = &expression{operator: level, left: left, right: right}
	}
	return left
}

func (p *parser) atom() *expression {
	if p.consume("(") {
		node := p.binary(disjunction)
		if node == nil || !p.consume(")") {
			return nil
		}
		return node
	}
	raw := p.take()
	if alias, ok := deprecatedTerms[strings.ToLower(raw)]; ok {
		return &expression{operator: term, base: alias[0], exception: alias[1]}
	}
	id := canonicalID(raw)
	if id == "" {
		return nil
	}
	node := &expression{operator: term, base: id}
	if p.consume("WITH") {
		node.exception = exceptions[strings.ToLower(p.take())]
		if node.exception == "" {
			return nil
		}
	}
	return node
}

func canonicalID(raw string) string {
	key := strings.ToLower(raw)
	if ref := reference.FindStringSubmatch(key); ref != nil {
		local := "LicenseRef-" + ref[3]
		if ref[1] != "" {
			return "DocumentRef-" + ref[2] + ":" + local
		}
		return local
	}
	key, plus := strings.CutSuffix(key, "+")
	id := ids[key]
	if id == "" {
		return ""
	}
	// SPDX deprecated the unsuffixed GNU IDs in favor of -only/-or-later.
	if modern := ids[key+"-only"]; modern != "" {
		id = modern
		if plus {
			return ids[key+"-or-later"]
		}
		return id
	}
	if plus {
		if !strings.HasSuffix(id, "-only") || ids[strings.TrimSuffix(key, "-only")+"-or-later"] == "" {
			return id + "+"
		}
		return ids[strings.TrimSuffix(key, "-only")+"-or-later"]
	}
	return id
}
