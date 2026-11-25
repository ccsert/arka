package spi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestParseSingleByteRange(t *testing.T) {
	tests := []struct {
		header           string
		size             int64
		want             ByteRange
		has, satisfiable bool
	}{
		{"", 6, ByteRange{}, false, true},
		{"items=0-2", 6, ByteRange{}, false, true},
		{"bytes=", 6, ByteRange{}, false, true},
		{"bytes=0-0,3-4", 6, ByteRange{}, false, true},
		{"Bytes=1-3", 6, ByteRange{1, 3}, true, true},
		{"bytes=0-0", 6, ByteRange{0, 0}, true, true},
		{"bytes=3-", 6, ByteRange{3, 5}, true, true},
		{"bytes=3-999999999999999999999", 6, ByteRange{3, 5}, true, true},
		{"bytes=-2", 6, ByteRange{4, 5}, true, true},
		{"bytes=-999999999999999999999", 6, ByteRange{0, 5}, true, true},
		{"bytes=5-3", 6, ByteRange{}, true, false},
		{"bytes=6-", 6, ByteRange{}, true, false},
		{"bytes=999999999999999999999-", 6, ByteRange{}, true, false},
		{"bytes=-0", 6, ByteRange{}, true, false},
		{"bytes=+1-2", 6, ByteRange{}, true, false},
		{"bytes=1", 6, ByteRange{}, true, false},
		{"bytes=0-0", 0, ByteRange{}, true, false},
	}
	for _, tt := range tests {
		got, has, sat := ParseSingleByteRange(tt.header, tt.size)
		if got != tt.want || has != tt.has || sat != tt.satisfiable {
			t.Errorf("range %q (size %d) = (%+v, %v, %v), want (%+v, %v, %v)", tt.header, tt.size, got, has, sat, tt.want, tt.has, tt.satisfiable)
		}
	}
}

func TestETagMatches(t *testing.T) {
	tests := []struct {
		header, etag string
		want         bool
	}{
		{`"abc"`, `"abc"`, true},
		{`W/"abc"`, `"abc"`, true},
		{`"abc"`, `W/"abc"`, true},
		{`"other", W/"a,b"`, `"a,b"`, true},
		{`  "other", , "abc" `, `"abc"`, true},
		{"*", "", true},
		{"", `"abc"`, false},
		{`"abc"`, "", false},
		{`"ABC"`, `"abc"`, false},
		{`abc`, `"abc"`, false},
		{`W/ "abc"`, `"abc"`, false},
		{`"abc"extra`, `"abc"`, false},
		{`"unterminated`, `"abc"`, false},
		{`"abc"`, `"abc"suffix`, false},
	}
	for _, tt := range tests {
		if got := ETagMatches(tt.header, tt.etag); got != tt.want {
			t.Errorf("ETagMatches(%q, %q) = %v, want %v", tt.header, tt.etag, got, tt.want)
		}
	}
}

type fallbackAssetRuntime struct {
	Runtime
	asset domain.Asset
	opens int
}

func (f *fallbackAssetRuntime) HeadAsset(context.Context, domain.Repository, string) (domain.Asset, error) {
	return f.asset, nil
}

func (f *fallbackAssetRuntime) GetAsset(context.Context, domain.Repository, string) (domain.Asset, io.ReadCloser, error) {
	f.opens++
	return f.asset, io.NopCloser(struct{ io.Reader }{strings.NewReader("abcdef")}), nil
}

func TestServeAssetFallback(t *testing.T) {
	tests := []struct {
		name, method, byteRange, ifNoneMatch, ifRange string
		status                                        int
		body, length, contentRange                    string
		opens                                         int
	}{
		{name: "full", method: http.MethodGet, status: 200, body: "abcdef", length: "6", opens: 1},
		{name: "partial", method: http.MethodGet, byteRange: "bytes=2-4", status: 206, body: "cde", length: "3", contentRange: "bytes 2-4/6", opens: 1},
		{name: "matching If-Range", method: http.MethodGet, byteRange: "bytes=2-4", ifRange: `"protocol-tag"`, status: 206, body: "cde", length: "3", contentRange: "bytes 2-4/6", opens: 1},
		{name: "weak If-Range", method: http.MethodGet, byteRange: "bytes=2-4", ifRange: `W/"protocol-tag"`, status: 200, body: "abcdef", length: "6", opens: 1},
		{name: "conditional before range", method: http.MethodGet, byteRange: "bytes=99-", ifNoneMatch: `W/"protocol-tag"`, status: 304},
		{name: "unsatisfiable", method: http.MethodGet, byteRange: "bytes=9-", status: 416, contentRange: "bytes */6"},
		{name: "head ignores range", method: http.MethodHead, byteRange: "bytes=9-", status: 200, length: "6"},
		{name: "conditional head", method: http.MethodHead, ifNoneMatch: "*", status: 304},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rt := &fallbackAssetRuntime{asset: domain.Asset{SHA256: "canonical", SHA1: "sha1", SizeBytes: 6}}
			req := httptest.NewRequest(tt.method, "/asset", nil)
			req.Header.Set("Range", tt.byteRange)
			req.Header.Set("If-None-Match", tt.ifNoneMatch)
			req.Header.Set("If-Range", tt.ifRange)
			rec := httptest.NewRecorder()
			err := ServeAsset(rec, req, rt, domain.Repository{}, "asset", ServeAssetOptions{
				AllowPresignRedirect: true,
				ContentTypeOverride:  "application/test",
				AssetHeaders:         func(h http.Header, _ domain.Asset) { h.Set("ETag", `"protocol-tag"`) },
			})
			if err != nil || rec.Code != tt.status || rec.Body.String() != tt.body || rt.opens != tt.opens {
				t.Fatalf("status = %d, body = %q, opens = %d, err = %v", rec.Code, rec.Body.String(), rt.opens, err)
			}
			if h := rec.Header(); h.Get("Content-Length") != tt.length || h.Get("Content-Range") != tt.contentRange ||
				h.Get("Accept-Ranges") != "bytes" || h.Get("ETag") != `"protocol-tag"` ||
				h.Get("X-Checksum-Sha1") != "sha1" || h.Get("Content-Type") != "application/test" || h.Get("Location") != "" {
				t.Fatalf("unexpected headers: %v", h)
			}
		})
	}
}
