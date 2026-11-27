package ohpm

import (
	"encoding/json"
	"io"
	"math/big"
	"regexp"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

func readArchiveManifest(body io.Reader, pkg, version string) map[string]json.RawMessage {
	raw, err := spi.GzipPackageFile(body, func(name string) bool {
		return name == "package/oh-package.json5" || name == "oh-package.json5"
	})
	if err != nil || len(raw) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		if json.Unmarshal(normalizeManifestJSON5(string(raw)), &fields) != nil {
			return nil
		}
	}
	var name, manifestVersion string
	if json.Unmarshal(fields["name"], &name) != nil || json.Unmarshal(fields["version"], &manifestVersion) != nil ||
		name != pkg || manifestVersion != version {
		return nil
	}
	return fields
}

// Tokenize comments, strings and identifiers together so quoted text is never
// mistaken for syntax. The result still goes through the standard JSON decoder.
var manifestToken = regexp.MustCompile(`"(?:\\[\s\S]|[^"\\])*"|'(?:\\[\s\S]|[^'\\])*'|//[^\r\n]*|/\*[\s\S]*?\*/|[+\-]?(?:0[xX][0-9a-fA-F]+|(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+\-]?[0-9]+)?)|[+\-](?:Infinity|NaN)\b|[\pL_$][\pL\pM\pN_$]*|[\s\p{Zs}\x{feff}]+|[\s\S]`)

func normalizeManifestJSON5(data string) []byte {
	const tokenLimit = 1 << 18
	tokens := manifestToken.FindAllString(data, tokenLimit+1)
	if len(tokens) > tokenLimit {
		return nil
	}
	var out strings.Builder
	for i, tok := range tokens {
		if strings.TrimSpace(strings.Trim(tok, "\ufeff")) == "" || strings.HasPrefix(tok, "//") || strings.HasPrefix(tok, "/*") {
			tokens[i] = ""
		}
	}
	for i, tok := range tokens {
		if tok == "" {
			continue
		}
		var next string
		for j := i + 1; j < len(tokens); j++ {
			if next = tokens[j]; next != "" {
				break
			}
		}
		switch {
		case tok[0] == '\'' || tok[0] == '"':
			writeManifestString(&out, tok)
		case tok == "," && (next == "}" || next == "]"):
		case next == ":" && (tok[0] == '_' || tok[0] == '$' || tok[0] >= 'A' && tok[0] <= 'Z' || tok[0] >= 'a' && tok[0] <= 'z' || tok[0] >= 0x80):
			quoted, _ := json.Marshal(tok)
			out.Write(quoted)
		case strings.ContainsRune("+-.0123456789", rune(tok[0])) || tok == "Infinity" || tok == "NaN":
			out.WriteString(normalizeManifestNumber(tok))
		default:
			out.WriteString(tok)
		}
		out.WriteByte(' ')
	}
	return []byte(out.String())
}

func writeManifestString(out *strings.Builder, token string) {
	if len(token) < 2 {
		out.WriteString(token)
		return
	}
	out.WriteByte('"')
	for i := 1; i < len(token)-1; i++ {
		switch token[i] {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			i++
			switch token[i] {
			case '\r':
				if token[i+1] == '\n' {
					i++
				}
			case '\n':
			case 'x':
				out.WriteString(`\u00`)
			case 'v':
				out.WriteString(`\u000b`)
			case '0':
				out.WriteString(`\u0000`)
			default:
				if strings.ContainsRune(`"\/bfnrtu`, rune(token[i])) {
					out.WriteByte('\\')
				}
				out.WriteByte(token[i])
			}
		default:
			out.WriteByte(token[i])
		}
	}
	out.WriteByte('"')
}

func normalizeManifestNumber(token string) string {
	if len(token) == 1 {
		return token
	}
	number := strings.TrimLeft(token, "+-")
	if number == "Infinity" || number == "NaN" {
		return "null"
	}
	if strings.HasPrefix(number, "0x") || strings.HasPrefix(number, "0X") {
		if len(number) > 258 {
			return token
		}
		if value, ok := new(big.Int).SetString(number[2:], 16); ok {
			if strings.HasPrefix(token, "-") {
				value.Neg(value)
			}
			return value.String()
		}
	}
	if strings.HasPrefix(number, ".") {
		number = "0" + number
	}
	if dot := strings.IndexByte(number, '.'); dot >= 0 && (dot+1 == len(number) || number[dot+1] == 'e' || number[dot+1] == 'E') {
		number = number[:dot+1] + "0" + number[dot+1:]
	}
	if strings.HasPrefix(token, "-") {
		return "-" + number
	}
	return number
}
