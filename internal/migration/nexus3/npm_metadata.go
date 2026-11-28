package nexus3

import (
	"bytes"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"

	"github.com/ccsert/arka/internal/spi"
)

const maxNexusPackument = 32 << 20

func isNexusPackument(asset spi.RemoteAsset) bool {
	if asset.SourceFormat != "npm" || !strings.HasPrefix(asset.ContentType, "application/json") ||
		asset.SizeBytes > maxNexusPackument {
		return false
	}
	prefix, name, scoped := strings.Cut(asset.Path, "/")
	return prefix != "" && (!scoped || strings.HasPrefix(prefix, "@") && name != "" && !strings.ContainsRune(name, '/'))
}

type prefetchedNexusBody struct {
	io.Reader
	io.Closer
}

func storedNexusPackument(body io.ReadCloser, asset spi.RemoteAsset) (io.ReadCloser, error) {
	serving, err := io.ReadAll(io.LimitReader(body, maxNexusPackument+1))
	if err != nil {
		_ = body.Close()
		return nil, err
	}
	if len(serving) > maxNexusPackument {
		return prefetchedNexusBody{io.MultiReader(bytes.NewReader(serving), body), body}, nil
	}
	_ = body.Close()
	if storage := removeNexusPackumentID(serving, asset.Path); storage != nil && matchesNexusPackument(storage, asset) {
		return io.NopCloser(bytes.NewReader(storage)), nil
	}
	return io.NopCloser(bytes.NewReader(serving)), nil
}

// Nexus OSS 3.76.1 prepends _id to a served npm packument. Its REST
// inventory describes the stored document, which omits that property.
func removeNexusPackumentID(serving []byte, path string) []byte {
	if !bytes.HasPrefix(serving, []byte(`{"_id":`)) {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(serving))
	_, _ = decoder.Token()
	_, _ = decoder.Token()
	id, err := decoder.Token()
	offset := decoder.InputOffset()
	if err != nil || id != path || offset >= int64(len(serving)) || serving[offset] != ',' {
		return nil
	}
	storage := make([]byte, 1, len(serving)-int(offset))
	storage[0] = '{'
	return append(storage, serving[offset+1:]...)
}

func matchesNexusPackument(storage []byte, asset spi.RemoteAsset) bool {
	if asset.SizeBytes > 0 && int64(len(storage)) != asset.SizeBytes {
		return false
	}
	switch {
	case asset.SHA256 != "":
		digest := sha256.Sum256(storage)
		return strings.EqualFold(asset.SHA256, hex.EncodeToString(digest[:]))
	case asset.SHA1 != "":
		digest := sha1.Sum(storage)
		return strings.EqualFold(asset.SHA1, hex.EncodeToString(digest[:]))
	case asset.MD5 != "":
		digest := md5.Sum(storage)
		return strings.EqualFold(asset.MD5, hex.EncodeToString(digest[:]))
	default:
		return false
	}
}
