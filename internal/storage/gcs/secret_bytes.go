package gcs

import (
	"encoding/hex"
	"errors"
)

// secretBytes decodes an ASCII PEM string directly into wipeable memory.
type secretBytes []byte

func (s *secretBytes) UnmarshalJSON(src []byte) (err error) {
	clear(*s)
	*s = nil
	if len(src) < 2 || src[0] != '"' || src[len(src)-1] != '"' {
		return errInvalidPEMString
	}
	src = src[1 : len(src)-1]
	decoded := make([]byte, 0, len(src))
	defer func() {
		if err != nil {
			clear(decoded)
		}
	}()
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '\\':
			i++
			if i >= len(src) {
				return errInvalidPEMString
			}
			switch src[i] {
			case '"', '\\', '/':
				c = src[i]
			case 'b':
				c = '\b'
			case 'f':
				c = '\f'
			case 'n':
				c = '\n'
			case 'r':
				c = '\r'
			case 't':
				c = '\t'
			case 'u':
				if len(src)-i <= 4 {
					return errInvalidPEMString
				}
				var code [2]byte
				if _, err := hex.Decode(code[:], src[i+1:i+5]); err != nil || code[0] != 0 || code[1] >= 128 {
					return errInvalidPEMString
				}
				c = code[1]
				i += 4
			default:
				return errInvalidPEMString
			}
		case c < ' ' || c >= 128 || c == '"':
			return errInvalidPEMString
		}
		decoded = append(decoded, c)
	}
	*s = decoded
	return nil
}

var errInvalidPEMString = errors.New("invalid JSON string for GCS private key")
