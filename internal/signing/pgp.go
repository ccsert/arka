package signing

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"hash"
	"io"
	"math/big"
	"strconv"
	"strings"
	"time"
)

type openPGPKey struct {
	private     *rsa.PrivateKey
	public      *rsa.PublicKey
	fingerprint [sha1.Size]byte
}

func generateOpenPGP(name string, bits int, now time.Time) (public, private, fingerprint, keyID string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return "", "", "", "", err
	}
	created := uint32(now.Unix())
	body := publicPacket(&key.PublicKey, created)
	fp := sha1.Sum(keyHashInput(body))
	uid := []byte(name)
	h := sha256.New()
	h.Write(keyHashInput(body))
	h.Write([]byte{0xb4})
	h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(uid))))
	h.Write(uid)
	sig, err := pgpSignature(h, key, fp, 0x13, created, true)
	if err != nil {
		return "", "", "", "", err
	}
	packets := packet(6, body)
	packets = append(packets, packet(13, uid)...)
	packets = append(packets, sig...)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", "", "", err
	}
	block := pem.Block{Type: "PRIVATE KEY", Bytes: der, Headers: map[string]string{"OpenPGP-Created": strconv.FormatUint(uint64(created), 10)}}
	return string(armor("PUBLIC KEY BLOCK", packets)), string(pem.EncodeToMemory(&block)), hex.EncodeToString(fp[:]), hex.EncodeToString(fp[12:]), nil
}

func publicPacket(key *rsa.PublicKey, created uint32) []byte {
	body := binary.BigEndian.AppendUint32([]byte{4}, created)
	body = append(body, 1)
	body = appendMPI(body, key.N)
	return appendMPI(body, big.NewInt(int64(key.E)))
}

func keyHashInput(body []byte) []byte {
	return append(binary.BigEndian.AppendUint16([]byte{0x99}, uint16(len(body))), body...)
}

func appendMPI(dst []byte, n *big.Int) []byte {
	return append(binary.BigEndian.AppendUint16(dst, uint16(n.BitLen())), n.Bytes()...)
}

func packet(tag byte, body []byte) []byte {
	header := packetLength([]byte{0xc0 | tag}, len(body))
	return append(header, body...)
}

func packetLength(dst []byte, n int) []byte {
	switch {
	case n < 192:
		return append(dst, byte(n))
	case n <= 8383:
		n -= 192
		return append(dst, byte(n>>8)+192, byte(n))
	default:
		return binary.BigEndian.AppendUint32(append(dst, 255), uint32(n))
	}
}

func subpacket(dst []byte, kind byte, body []byte) []byte {
	return append(append(packetLength(dst, len(body)+1), kind), body...)
}

func pgpSignature(h hash.Hash, key *rsa.PrivateKey, fp [sha1.Size]byte, kind byte, created uint32, certify bool) ([]byte, error) {
	hashed := subpacket(nil, 2, binary.BigEndian.AppendUint32(nil, created))
	hashed = subpacket(hashed, 33, append([]byte{4}, fp[:]...))
	if certify {
		hashed = subpacket(hashed, 27, []byte{3})
	}
	header := binary.BigEndian.AppendUint16([]byte{4, kind, 1, 8}, uint16(len(hashed)))
	header = append(header, hashed...)
	digest := signatureDigest(h, header)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest)
	if err != nil {
		return nil, err
	}
	issuer := subpacket(nil, 16, fp[12:])
	body := binary.BigEndian.AppendUint16(header, uint16(len(issuer)))
	body = append(body, issuer...)
	body = append(body, digest[:2]...)
	return packet(2, appendMPI(body, new(big.Int).SetBytes(sig))), nil
}

func signatureDigest(h hash.Hash, header []byte) []byte {
	h.Write(header)
	h.Write(binary.BigEndian.AppendUint32([]byte{4, 255}, uint32(len(header))))
	return h.Sum(nil)
}

func parsePrivateKey(raw []byte) (openPGPKey, error) {
	block, rest := pem.Decode(raw)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 || block.Type != "PRIVATE KEY" {
		return openPGPKey{}, errors.New("invalid OpenPGP PKCS8 key")
	}
	created, err := strconv.ParseUint(block.Headers["OpenPGP-Created"], 10, 32)
	if err != nil {
		return openPGPKey{}, errors.New("missing OpenPGP key creation time")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return openPGPKey{}, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok || (key.N.BitLen() != 2048 && key.N.BitLen() != 4096) {
		return openPGPKey{}, errors.New("unsupported OpenPGP RSA key")
	}
	return openPGPKey{private: key, public: &key.PublicKey, fingerprint: sha1.Sum(keyHashInput(publicPacket(&key.PublicKey, uint32(created))))}, nil
}

func SignDetachedASCII(privPEM, plaintext []byte) ([]byte, error) {
	return signASCII(privPEM, plaintext, 0)
}

func signASCII(privPEM, plaintext []byte, kind byte) ([]byte, error) {
	key, err := parsePrivateKey(privPEM)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write(plaintext)
	sig, err := pgpSignature(h, key.private, key.fingerprint, kind, uint32(time.Now().Unix()), false)
	if err != nil {
		return nil, err
	}
	return armor("SIGNATURE", sig), nil
}

const clearHeader = "-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n\n"

func SignClearsign(privPEM, plaintext []byte) ([]byte, error) {
	lines := strings.Split(strings.TrimSuffix(normalizeNewlines(string(plaintext)), "\n"), "\n")
	sig, err := signASCII(privPEM, canonicalText(lines), 1)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	out.WriteString(clearHeader)
	for _, line := range lines {
		if strings.HasPrefix(line, "-") {
			out.WriteString("- ")
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	out.Write(sig)
	return out.Bytes(), nil
}

func normalizeNewlines(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

func canonicalText(lines []string) []byte {
	trimmed := make([]string, len(lines))
	for i, line := range lines {
		trimmed[i] = strings.TrimRight(line, " \t")
	}
	return []byte(strings.Join(trimmed, "\r\n"))
}

func VerifyDetachedASCII(public, signature, plaintext []byte) error {
	_, err := VerifyDetachedReader(public, signature, bytes.NewReader(plaintext))
	return err
}

func VerifyDetachedReader(public, signature []byte, plaintext io.Reader) (string, error) {
	parsed, err := parseOpenPGPVerify(public, signature, 0)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, plaintext); err != nil {
		return "", err
	}
	return parsed.verify(h)
}

func VerifyClearsign(public, signed []byte) error {
	content, ok := strings.CutPrefix(normalizeNewlines(string(signed)), clearHeader)
	if !ok {
		return errors.New("invalid OpenPGP cleartext header")
	}
	plaintext, signature, ok := strings.Cut(content, "\n-----BEGIN PGP SIGNATURE-----")
	if !ok {
		return errors.New("missing OpenPGP cleartext signature")
	}
	lines := strings.Split(plaintext, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "- ") {
			lines[i] = line[2:]
		} else if strings.HasPrefix(line, "-") {
			return errors.New("invalid OpenPGP dash escape")
		}
	}
	h := sha256.New()
	h.Write(canonicalText(lines))
	_, err := verifyOpenPGP(public, []byte("-----BEGIN PGP SIGNATURE-----"+signature), h, 1)
	return err
}
