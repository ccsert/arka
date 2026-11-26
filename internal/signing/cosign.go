package signing

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

func GenerateECDSA() (publicPEM, privatePEM, fingerprint string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", "", err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: public})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private})), keyFingerprint(public), nil
}

func keyFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func VerifyCosignOrDSSE(publicKeyPEM, signatureB64 string, payloadJSON []byte, expectedSHA256 string) error {
	_, err := VerifyProvenance(publicKeyPEM, signatureB64, payloadJSON, expectedSHA256)
	return err
}

type signedPayload struct {
	PayloadType string `json:"payloadType"`
	Payload     string `json:"payload"`
	Signatures  []struct {
		Sig string `json:"sig"`
	} `json:"signatures"`
	Critical struct {
		Type  string `json:"type"`
		Image struct {
			Digest string `json:"docker-manifest-digest"`
		} `json:"image"`
	} `json:"critical"`
}

func VerifyProvenance(publicKeyPEM, signatureB64 string, payloadJSON []byte, expectedSHA256 string) (string, error) {
	if decoded, err := hex.DecodeString(expectedSHA256); err != nil || len(decoded) != sha256.Size {
		return "", errors.New("invalid expected SHA-256")
	}
	block, rest := pem.Decode([]byte(publicKeyPEM))
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return "", errors.New("invalid public key PEM")
	}
	var key crypto.PublicKey
	var err error
	switch block.Type {
	case "PUBLIC KEY":
		key, err = x509.ParsePKIXPublicKey(block.Bytes)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
	default:
		return "", errors.New("expected a public key PEM")
	}
	if err != nil {
		return "", err
	}
	public, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		return "", err
	}
	var envelope signedPayload
	if err := json.Unmarshal(payloadJSON, &envelope); err != nil {
		return "", errors.New("invalid signature payload JSON")
	}
	if envelope.PayloadType != "" {
		if err := verifyDSSE(key, envelope, expectedSHA256); err != nil {
			return "", err
		}
	} else {
		if envelope.Critical.Type != "cosign container image signature" {
			return "", errors.New("Cosign payload requires critical.type=cosign container image signature")
		}
		if envelope.Critical.Image.Digest != "sha256:"+expectedSHA256 {
			return "", errors.New("Cosign payload digest does not match asset")
		}
		if !verifySignature(key, signatureB64, payloadJSON) {
			return "", errors.New("invalid Cosign signature")
		}
	}
	return keyFingerprint(public), nil
}

func decodeBase64Flexible(encoded string) ([]byte, error) {
	encoded = strings.TrimSpace(encoded)
	if b, err := base64.StdEncoding.DecodeString(encoded); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(encoded); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(encoded)
}

func verifyDSSE(key crypto.PublicKey, envelope signedPayload, expected string) error {
	if envelope.PayloadType != "application/vnd.in-toto+json" {
		return errors.New("invalid DSSE in-toto media type")
	}
	statement, err := decodeBase64Flexible(envelope.Payload)
	if err != nil {
		return errors.New("invalid DSSE payload encoding")
	}
	var subject struct {
		Type    string `json:"_type"`
		Subject []struct {
			Digest struct {
				SHA256 string `json:"sha256"`
			} `json:"digest"`
		} `json:"subject"`
	}
	if err := json.Unmarshal(statement, &subject); err != nil || (subject.Type != "https://in-toto.io/Statement/v1" && subject.Type != "https://in-toto.io/Statement/v0.1") {
		return errors.New("invalid in-toto statement")
	}
	matched := false
	for _, s := range subject.Subject {
		matched = matched || s.Digest.SHA256 == expected
	}
	if !matched {
		return errors.New("in-toto subject digest does not match asset")
	}
	pae := append(fmt.Appendf(nil, "DSSEv1 %d %s %d ", len(envelope.PayloadType), envelope.PayloadType, len(statement)), statement...)
	for _, sig := range envelope.Signatures {
		if verifySignature(key, sig.Sig, pae) {
			return nil
		}
	}
	return errors.New("invalid DSSE signature")
}

func verifySignature(key crypto.PublicKey, encoded string, payload []byte) bool {
	signature, err := decodeBase64Flexible(encoded)
	if err != nil {
		return false
	}
	digest := sha256.Sum256(payload)
	switch key := key.(type) {
	case *ecdsa.PublicKey:
		return key.Curve == elliptic.P256() && ecdsa.VerifyASN1(key, digest[:], signature)
	case *rsa.PublicKey:
		return key.N.BitLen() >= 2048 && rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
	default:
		return false
	}
}
