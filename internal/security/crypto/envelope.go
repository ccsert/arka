// Package crypto protects recoverable registry credentials with versioned AEAD envelopes.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

var validID = regexp.MustCompile("^[A-Za-z0-9._-]{1,64}$")

type Keyring struct {
	active string
	keys   map[string]cipher.AEAD
}

// Keys are exactly 32 bytes encoded in standard base64 or hex. previousJSON
// maps additional readable key IDs to their keys; only active is used for writes.
func New(id, key, previousJSON string) (*Keyring, error) {
	keys := map[string]string{}
	if previousJSON != "" {
		if err := json.Unmarshal([]byte(previousJSON), &keys); err != nil || keys == nil {
			return nil, errors.New("invalid ARKA_CREDENTIAL_PREVIOUS_KEYS (expected JSON object)")
		}
	}
	if _, ok := keys[id]; ok {
		return nil, errors.New("active credential key ID also occurs in previous keys")
	}
	keys[id] = key
	r := &Keyring{active: id, keys: make(map[string]cipher.AEAD, len(keys))}
	for name, encoded := range keys {
		if !validID.MatchString(name) {
			return nil, errors.New("invalid credential key ID")
		}
		var raw []byte
		var err error
		if len(encoded) == 64 {
			raw, err = hex.DecodeString(encoded)
		} else {
			raw, err = base64.StdEncoding.DecodeString(encoded)
		}
		if err != nil || len(raw) != 32 {
			return nil, errors.New("credential keys must encode exactly 32 bytes")
		}
		block, _ := aes.NewCipher(raw)
		aead, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil, err
		}
		r.keys[name] = aead
	}
	return r, nil
}
func (r *Keyring) Seal(scope, value string) string {
	if value == "" {
		return ""
	}
	prefix := "enc:v1:" + r.active + ":"
	data := r.keys[r.active].Seal(nil, nil, []byte(value), []byte(prefix+scope))
	return prefix + base64.RawStdEncoding.EncodeToString(data)
}

// Open accepts historical cleartext only outside the reserved envelope namespace.
// Returns the key ID, or the empty string for legacy data.
func (r *Keyring) Open(scope, value string) (string, string, error) {
	return r.open(scope, value, false)
}

// OpenStrict accepts only canonical Base64 when decoding an envelope.
func (r *Keyring) OpenStrict(scope, value string) (string, string, error) {
	return r.open(scope, value, true)
}

func (r *Keyring) open(scope, value string, strict bool) (string, string, error) {
	if !strings.HasPrefix(value, "enc:") {
		return value, "", nil
	}
	v := strings.SplitN(value, ":", 4)
	if len(v) != 4 || v[1] != "v1" {
		return "", "", errors.New("unsupported credential envelope")
	}
	aead, ok := r.keys[v[2]]
	if !ok {
		return "", "", errors.New("credential decryption key is unavailable")
	}
	encoding := base64.RawStdEncoding
	if strict {
		if strings.ContainsAny(v[3], "\r\n") {
			return "", "", errors.New("malformed credential ciphertext")
		}
		encoding = encoding.Strict()
	}
	data, err := encoding.DecodeString(v[3])
	if err != nil || len(data) < aead.Overhead() {
		return "", "", errors.New("malformed credential ciphertext")
	}
	plain, err := aead.Open(nil, nil, data, []byte(strings.Join(v[:3], ":")+":"+scope))
	if err != nil {
		return "", "", errors.New("credential authentication failed")
	}
	return string(plain), v[2], nil
}
func (r *Keyring) ActiveID() string { return r.active }
