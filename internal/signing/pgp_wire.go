package signing

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"strings"
)

func armor(kind string, raw []byte) []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "-----BEGIN PGP %s-----\n\n", kind)
	encoded := base64.StdEncoding.EncodeToString(raw)
	for len(encoded) > 64 {
		out.WriteString(encoded[:64])
		out.WriteByte('\n')
		encoded = encoded[64:]
	}
	checksum := binary.BigEndian.AppendUint32(nil, crc24(raw))
	fmt.Fprintf(&out, "%s\n=%s\n-----END PGP %s-----\n", encoded, base64.StdEncoding.EncodeToString(checksum[1:]), kind)
	return out.Bytes()
}

func crc24(raw []byte) uint32 {
	crc := uint32(0xb704ce)
	for _, b := range raw {
		crc ^= uint32(b) << 16
		for range 8 {
			crc <<= 1
			if crc&0x1000000 != 0 {
				crc ^= 0x1864cfb
			}
		}
	}
	return crc & 0xffffff
}

var errPGPWire = errors.New("invalid OpenPGP packet or armor")

func dearmor(kind string, raw []byte) ([]byte, error) {
	start := "-----BEGIN PGP " + kind + "-----\n"
	end := "\n-----END PGP " + kind + "-----"
	text, ok := strings.CutPrefix(strings.TrimSpace(normalizeNewlines(string(raw))), start)
	if !ok {
		return nil, errPGPWire
	}
	text, ok = strings.CutSuffix(text, end)
	if !ok {
		return nil, errPGPWire
	}
	if strings.HasPrefix(text, "\n") {
		text = text[1:]
	} else {
		_, text, ok = strings.Cut(text, "\n\n")
		if !ok {
			return nil, errPGPWire
		}
	}
	encoded, checksum, ok := strings.Cut(text, "\n=")
	if !ok {
		return nil, errPGPWire
	}
	body, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, errPGPWire
	}
	sum, err := base64.StdEncoding.Strict().DecodeString(checksum)
	if err != nil || len(sum) != 3 {
		return nil, errPGPWire
	}
	want := binary.BigEndian.AppendUint32(nil, crc24(body))
	if !bytes.Equal(want[1:], sum) {
		return nil, errPGPWire
	}
	return body, nil
}

func readPacket(raw []byte, tag byte) (body, rest []byte, err error) {
	if len(raw) < 2 || raw[0]&0x80 == 0 {
		return nil, nil, errPGPWire
	}
	header := raw[0]
	raw = raw[1:]
	var n uint32
	if header&0x40 != 0 {
		if header&0x3f != tag {
			return nil, nil, errPGPWire
		}
		b := raw[0]
		raw = raw[1:]
		switch {
		case b < 192:
			n = uint32(b)
		case b < 224 && len(raw) >= 1:
			n = (uint32(b)-192)*256 + uint32(raw[0]) + 192
			raw = raw[1:]
		case b == 255 && len(raw) >= 4:
			n = binary.BigEndian.Uint32(raw)
			raw = raw[4:]
		default:
			return nil, nil, errPGPWire
		}
	} else {
		if (header>>2)&15 != tag {
			return nil, nil, errPGPWire
		}
		switch header & 3 {
		case 0:
			n = uint32(raw[0])
			raw = raw[1:]
		case 1:
			if len(raw) < 2 {
				return nil, nil, errPGPWire
			}
			n = uint32(binary.BigEndian.Uint16(raw))
			raw = raw[2:]
		case 2:
			if len(raw) < 4 {
				return nil, nil, errPGPWire
			}
			n = binary.BigEndian.Uint32(raw)
			raw = raw[4:]
		default:
			return nil, nil, errPGPWire
		}
	}
	if uint64(n) > uint64(len(raw)) {
		return nil, nil, errPGPWire
	}
	return raw[:n], raw[n:], nil
}

func readMPI(raw []byte) (*big.Int, []byte, error) {
	if len(raw) < 2 {
		return nil, nil, errPGPWire
	}
	bits := int(binary.BigEndian.Uint16(raw))
	n := (bits + 7) / 8
	if n > len(raw)-2 {
		return nil, nil, errPGPWire
	}
	value := new(big.Int).SetBytes(raw[2 : 2+n])
	if value.BitLen() != bits {
		return nil, nil, errPGPWire
	}
	return value, raw[2+n:], nil
}

func parseOpenPGPPublic(public []byte) (openPGPKey, error) {
	raw, err := dearmor("PUBLIC KEY BLOCK", public)
	if err != nil {
		return openPGPKey{}, err
	}
	body, _, err := readPacket(raw, 6)
	if err != nil || len(body) < 6 || body[0] != 4 || len(body) > 65535 || (body[5] != 1 && body[5] != 3) {
		return openPGPKey{}, errPGPWire
	}
	n, rest, err := readMPI(body[6:])
	if err != nil || n.BitLen() < 2048 || n.BitLen() > 4096 || n.Bit(0) == 0 {
		return openPGPKey{}, errPGPWire
	}
	e, rest, err := readMPI(rest)
	if err != nil || len(rest) != 0 || e.BitLen() > 31 || e.Int64() < 3 || e.Bit(0) == 0 {
		return openPGPKey{}, errPGPWire
	}
	return openPGPKey{public: &rsa.PublicKey{N: n, E: int(e.Int64())}, fingerprint: sha1.Sum(keyHashInput(body))}, nil
}

type parsedPGPVerify struct {
	key        openPGPKey
	header     []byte
	hashPrefix []byte
	sigBytes   []byte
}

func parseOpenPGPVerify(public, signature []byte, kind byte) (parsedPGPVerify, error) {
	key, err := parseOpenPGPPublic(public)
	if err != nil {
		return parsedPGPVerify{}, err
	}
	raw, err := dearmor("SIGNATURE", signature)
	if err != nil {
		return parsedPGPVerify{}, err
	}
	sig, rest, err := readPacket(raw, 2)
	if err != nil || len(rest) != 0 || len(sig) < 10 || sig[0] != 4 || sig[1] != kind || (sig[2] != 1 && sig[2] != 3) || sig[3] != 8 {
		return parsedPGPVerify{}, errPGPWire
	}
	hashedEnd := 6 + int(binary.BigEndian.Uint16(sig[4:6]))
	if hashedEnd+4 > len(sig) {
		return parsedPGPVerify{}, errPGPWire
	}
	unhashedEnd := hashedEnd + 2 + int(binary.BigEndian.Uint16(sig[hashedEnd:hashedEnd+2]))
	if unhashedEnd+2 > len(sig) {
		return parsedPGPVerify{}, errPGPWire
	}
	n, rest, err := readMPI(sig[unhashedEnd+2:])
	if err != nil || len(rest) != 0 || n.BitLen() > key.public.N.BitLen() {
		return parsedPGPVerify{}, errPGPWire
	}
	return parsedPGPVerify{
		key:        key,
		header:     sig[:hashedEnd],
		hashPrefix: sig[unhashedEnd : unhashedEnd+2],
		sigBytes:   n.FillBytes(make([]byte, key.public.Size())),
	}, nil
}

func (p parsedPGPVerify) verify(h hash.Hash) (string, error) {
	digest := signatureDigest(h, p.header)
	if !bytes.Equal(digest[:2], p.hashPrefix) {
		return "", errPGPWire
	}
	if err := rsa.VerifyPKCS1v15(p.key.public, crypto.SHA256, digest, p.sigBytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(p.key.fingerprint[:]), nil
}

func verifyOpenPGP(public, signature []byte, h hash.Hash, kind byte) (string, error) {
	parsed, err := parseOpenPGPVerify(public, signature, kind)
	if err != nil {
		return "", err
	}
	return parsed.verify(h)
}
