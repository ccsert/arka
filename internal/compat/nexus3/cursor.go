package nexus3

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
	"github.com/google/uuid"
)

type cursor struct {
	Key   spi.CatalogCursor
	Until int64
}

func (a *adapter) signCursor(binding string, payload []byte) []byte {
	mac := hmac.New(sha256.New, a.cursorKey[:])
	mac.Write([]byte(binding))
	mac.Write([]byte{0})
	mac.Write(payload)
	return mac.Sum(nil)
}
func (a *adapter) encodeCursor(key spi.CatalogCursor, binding string) string {
	payload, _ := json.Marshal(cursor{Key: key, Until: a.now().Add(15 * time.Minute).Unix()})
	b64 := base64.RawURLEncoding
	return b64.EncodeToString(payload) + "." + b64.EncodeToString(a.signCursor(binding, payload))
}
func (a *adapter) decodeCursor(token, binding string) (spi.CatalogCursor, error) {
	invalid := domain.InvalidInput("invalid or expired continuation token")
	raw, sig, ok := strings.Cut(token, ".")
	if !ok || len(token) > 8192 {
		return spi.CatalogCursor{}, invalid
	}
	b64 := base64.RawURLEncoding.Strict()
	payload, err := b64.DecodeString(raw)
	signature, sigErr := b64.DecodeString(sig)
	if err != nil || sigErr != nil || !hmac.Equal(signature, a.signCursor(binding, payload)) {
		return spi.CatalogCursor{}, invalid
	}
	var c cursor
	if json.Unmarshal(payload, &c) != nil || c.Until <= a.now().Unix() || uuid.Validate(c.Key.ID) != nil || c.Key.Repository == "" {
		return spi.CatalogCursor{}, invalid
	}
	return c.Key, nil
}
