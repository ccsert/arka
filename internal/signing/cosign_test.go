package signing

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"strings"
	"testing"
)

func TestCosignAndDSSE(t *testing.T) {
	public, private, fp, err := GenerateECDSA()
	if err != nil {
		t.Fatal(err)
	}
	if len(fp) != 64 {
		t.Fatalf("unexpected fingerprint %q", fp)
	}
	block, _ := pem.Decode([]byte(private))
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	sign := func(raw []byte) string {
		digest := sha256.Sum256(raw)
		signature, err := ecdsa.SignASN1(rand.Reader, key.(*ecdsa.PrivateKey), digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(signature)
	}
	expected := strings.Repeat("a", 64)
	wrong := strings.Repeat("b", 64)
	cosign := fmt.Appendf(nil, `{ "critical": { "type": "cosign container image signature", "image": { "docker-manifest-digest": "sha256:%s" } } }`, expected)
	signature := sign(cosign)
	if err := VerifyCosignOrDSSE(public, signature, cosign, expected); err != nil {
		t.Fatal(err)
	}
	missingType := fmt.Appendf(nil, `{ "critical": { "image": { "docker-manifest-digest": "sha256:%s" } } }`, expected)
	if err := VerifyCosignOrDSSE(public, sign(missingType), missingType, expected); err == nil {
		t.Fatal("accepted Cosign payload missing critical.type")
	}
	if err := VerifyCosignOrDSSE(public, signature, cosign, wrong); err == nil {
		t.Fatal("accepted wrong Cosign digest")
	}
	missing := []byte(`{"critical":{"type":"cosign container image signature","image":{}}}`)
	if err := VerifyCosignOrDSSE(public, sign(missing), missing, expected); err == nil {
		t.Fatal("accepted unbound Cosign payload")
	}
	if err := VerifyCosignOrDSSE(public, sign([]byte("tampered")), cosign, expected); err == nil {
		t.Fatal("accepted wrong Cosign signature")
	}

	mediaType := "application/vnd.in-toto+json"
	statement := fmt.Appendf(nil, `{"_type":"https://in-toto.io/Statement/v1","subject":[{"digest":{"sha256":"%s"}}]}`, expected)
	pae := fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(mediaType), mediaType, len(statement), statement)
	envelope := signedPayload{PayloadType: mediaType, Payload: base64.URLEncoding.EncodeToString(statement), Signatures: []struct {
		Sig string `json:"sig"`
	}{{Sig: sign(pae)}}}
	raw, err := json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCosignOrDSSE(public, "", raw, expected); err != nil {
		t.Fatal(err)
	}
	noTypeStmt := fmt.Appendf(nil, `{"subject":[{"digest":{"sha256":"%s"}}]}`, expected)
	noTypePAE := fmt.Appendf(nil, "DSSEv1 %d %s %d %s", len(mediaType), mediaType, len(noTypeStmt), noTypeStmt)
	noTypeEnv, _ := json.Marshal(signedPayload{PayloadType: mediaType, Payload: base64.StdEncoding.EncodeToString(noTypeStmt), Signatures: []struct {
		Sig string `json:"sig"`
	}{{Sig: sign(noTypePAE)}}})
	if err := VerifyCosignOrDSSE(public, "", noTypeEnv, expected); err == nil {
		t.Fatal("accepted DSSE statement missing _type")
	}
	if err := VerifyCosignOrDSSE(public, "", raw, wrong); err == nil {
		t.Fatal("accepted wrong DSSE subject")
	}
	envelope.Signatures[0].Sig = signature
	raw, err = json.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCosignOrDSSE(public, sign(pae), raw, expected); err == nil {
		t.Fatal("accepted tampered DSSE envelope")
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaPublic := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&rsaKey.PublicKey)})
	digest := sha256.Sum256(cosign)
	rsaSignature, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyCosignOrDSSE(string(rsaPublic), base64.StdEncoding.EncodeToString(rsaSignature), cosign, expected); err != nil {
		t.Fatal(err)
	}
}
