package apt

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSignatureRefreshWindow(t *testing.T) {
	d, rt, req, _ := indexFixture(t)
	now := time.Unix(1740000000, 0).UTC()
	d.now = func() time.Time { return now }
	req.Repository.FormatConfig = json.RawMessage(`{"aptSignatureRefreshSeconds":60,"aptSignatureValiditySeconds":100}`)
	signer := &rotatingSigner{indexProbe: rt, key: "first"}
	req.RelPath = "dists/stable/InRelease"
	first := indexResponse(d, signer, req, "")
	if first.Code != http.StatusOK || first.Header().Get("X-Arka-APT-Signed-At") != now.Format(time.RFC3339) {
		t.Fatalf("first signed release: %d %v", first.Code, first.Header())
	}
	initialTag := first.Header().Get("ETag")
	req.RelPath = "dists/stable/Release"
	release := indexResponse(d, signer, req, "")
	if !strings.Contains(release.Body.String(), "Valid-Until: "+now.Add(100*time.Second).Format(http.TimeFormat)) {
		t.Fatalf("expiry was not placed in signed Release: %s", release.Body)
	}
	req.RelPath = "dists/stable/Release.gpg"
	detached := indexResponse(d, signer, req, "")
	if detached.Body.String() != "first"+release.Body.String() || signer.signatures != 2 {
		t.Fatal("clear-signed and detached variants were not cached as one generation")
	}
	now = now.Add(45 * time.Second)
	req.RelPath = "dists/stable/InRelease"
	same := indexResponse(d, signer, req, initialTag)
	if same.Code != http.StatusNotModified || same.Header().Get("Warning") == "" {
		t.Fatalf("warm metadata should warn when near expiry: %d %v", same.Code, same.Header())
	}
	now = now.Add(15 * time.Second)
	next := indexResponse(d, signer, req, initialTag)
	if next.Code != http.StatusOK || next.Header().Get("ETag") == initialTag || signer.signatures != 4 {
		t.Fatalf("signature did not refresh on interval: %d %v (%d)", next.Code, next.Header(), signer.signatures)
	}
	signer.key = "next"
	rotated := indexResponse(d, signer, req, next.Header().Get("ETag"))
	if rotated.Code != http.StatusOK || !strings.HasPrefix(rotated.Body.String(), "next") || signer.signatures != 6 {
		t.Fatalf("signature did not refresh on key rotation: %d %v (%d)", rotated.Code, rotated.Header(), signer.signatures)
	}
}
