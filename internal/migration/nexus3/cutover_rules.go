package nexus3

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/security/csel"
)

// Recognize comparisons independently from boolean punctuation. The portable
// compiler then validates the complete grammar, including operator precedence.
var nexusComparison = regexp.MustCompile(`^(format|path)\s*(==|=\^|=~)\s*("(?:[^"\\]|\\\\)*"|'(?:[^'\\]|\\\\)*')`)
var nexusBoolean = regexp.MustCompile("^(?:&&|\\|\\||and\\b|or\\b|[()])")

func portableSelector(typ, expression string) (string, error) {
	if !strings.EqualFold(typ, "csel") {
		return "", fmt.Errorf("selector language %q requires manual conversion", typ)
	}
	if len(expression) > 8192 {
		return "", fmt.Errorf("selector expression exceeds the portable limit")
	}
	var parts []string
	for rest := strings.TrimSpace(expression); rest != ""; rest = strings.TrimSpace(rest) {
		if token := nexusBoolean.FindString(rest); token != "" {
			parts = append(parts, token)
			rest = rest[len(token):]
			continue
		}
		match := nexusComparison.FindStringSubmatch(rest)
		if match == nil {
			return "", fmt.Errorf("only portable path and exact format comparisons can be converted")
		}
		field, op, quote := match[1], match[2], match[3]
		value := strings.ReplaceAll(quote[1:len(quote)-1], "\\\\", "\\")
		if field == "format" {
			normalized := normalizeNexusFormat(value)
			if op != "==" || normalized == "" || value != strings.ToLower(value) || value != strings.TrimSpace(value) {
				return "", fmt.Errorf("non-exact or unsupported format comparison")
			}
			value = normalized
		} else {
			if op == "=~" {
				var err error
				value, err = portableNexusPattern(strings.TrimPrefix(value, "^"))
				if err != nil {
					return "", err
				}
			} else if !strings.HasPrefix(value, "/") || strings.ContainsRune(value, '\\') {
				return "", fmt.Errorf("Nexus selector paths must start with a slash and use portable literals")
			}
		}
		delimiter := quote[:1]
		parts = append(parts, field, op, delimiter+strings.ReplaceAll(value, "\\", "\\\\")+delimiter)
		rest = rest[len(match[0]):]
	}
	out := strings.Join(parts, " ")
	if _, err := csel.Compile(out); err != nil {
		return "", fmt.Errorf("portable CSEL validation: %w", err)
	}
	return out, nil
}

// Nexus decodes and regroups query parameters. Path-prefix matchers allow
// decoded matching without depending on the ordering of those parameters.
func portableRoutingPattern(pattern string) (string, error) {
	prefix, ok := strings.CutSuffix(strings.TrimPrefix(pattern, "^"), ".*")
	if !ok || !strings.HasPrefix(prefix, "/") || strings.ContainsAny(prefix, "?%") {
		return "", fmt.Errorf("routing matcher is not a query-independent path prefix")
	}
	literal, err := portableNexusPattern(prefix)
	if err != nil || strings.Contains(literal, "[^") {
		return "", fmt.Errorf("routing matcher is not a query-independent path prefix")
	}
	return portableNexusPattern(prefix + ".*")
}

// Compile a conservative intersection of Java and RE2. Java's default dot
// excludes additional line terminators, so encode that behavior explicitly.
func portableNexusPattern(pattern string) (string, error) {
	if !strings.HasPrefix(pattern, "/") || len(pattern) > 4096 {
		return "", fmt.Errorf("a portable matcher must start with a slash and fit in 4096 bytes")
	}
	var out strings.Builder
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		switch {
		case ch == '.' && i+1 < len(pattern) && pattern[i+1] == '*':
			out.WriteString("[^\\n\\r\\x{85}\\x{2028}\\x{2029}]*")
			i++
		case ch == '\\' && i+1 < len(pattern) && strings.ContainsRune(".-+*?[](){}|^$\\", rune(pattern[i+1])):
			out.WriteString(regexp.QuoteMeta(string(pattern[i+1])))
			i++
		case ch >= ' ' && ch <= '~' && !strings.ContainsRune(".+*?[](){}|^$\\", rune(ch)):
			out.WriteByte(ch)
		default:
			return "", fmt.Errorf("matcher uses a construct outside the verified Java/RE2 subset")
		}
	}
	result := out.String()
	if len(result) > 4096 {
		return "", fmt.Errorf("converted matcher exceeds the portable limit")
	}
	if _, err := regexp.Compile("\\A(?:" + result + ")\\z"); err != nil {
		return "", err
	}
	return result, nil
}
