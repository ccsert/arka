package gcs

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestSecretBytesDecodesAndClearsReplacedPEM(t *testing.T) {
	var secret secretBytes
	if err := json.Unmarshal([]byte(`"A\u0042\n\r\t\/\\\""`), &secret); err != nil ||
		!bytes.Equal(secret, []byte("AB\n\r\t/\\\"")) {
		t.Fatalf("unexpected ASCII JSON decoding: %v", err)
	}
	old := secret
	if err := json.Unmarshal([]byte(`"updated"`), &secret); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(old, make([]byte, len(old))) {
		t.Fatal("replaced private key bytes were not cleared")
	}
	old = secret
	if err := json.Unmarshal([]byte(`"partial\u00e9"`), &secret); err == nil {
		t.Fatal("non-ASCII PEM data was accepted")
	}
	if !bytes.Equal(old, make([]byte, len(old))) || secret != nil {
		t.Fatal("failed decoding left private key bytes in the destination")
	}
}
