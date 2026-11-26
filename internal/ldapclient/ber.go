package ldapclient

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	maxMessage = 1 << 20
	maxDepth   = 16
)

var errBER = errors.New("invalid LDAP BER encoding")

func tlv(tag byte, pieces ...[]byte) []byte {
	length := 0
	for _, piece := range pieces {
		length += len(piece)
	}
	var header [6]byte
	header[0] = tag
	offset := 2
	if length < 128 {
		header[1] = byte(length)
	} else {
		var width int
		for n := length; n != 0; n >>= 8 {
			width++
		}
		header[1] = 0x80 | byte(width)
		for i := width - 1; i >= 0; i-- {
			header[offset] = byte(length >> (8 * i))
			offset++
		}
	}
	out := make([]byte, offset, offset+length)
	copy(out, header[:offset])
	for _, piece := range pieces {
		out = append(out, piece...)
	}
	return out
}

func octet(s string) []byte { return tlv(0x04, []byte(s)) }

func integer(tag byte, n int) []byte {
	var raw [5]byte
	binary.BigEndian.PutUint32(raw[1:], uint32(n))
	i := 0
	for i < 4 && raw[i] == 0 && raw[i+1]&0x80 == 0 {
		i++
	}
	return tlv(tag, raw[i:])
}

func positiveInteger(value []byte) (int, error) {
	if len(value) == 0 || len(value) > 4 || value[0]&0x80 != 0 {
		return 0, errBER
	}
	n := 0
	for _, b := range value {
		n = n<<8 | int(b)
	}
	return n, nil
}

func lengthOf(first byte, suffix []byte) (int, error) {
	if first < 128 {
		return int(first), nil
	}
	width := int(first & 0x7f)
	if width == 0 || width > 3 || len(suffix) < width {
		return 0, errBER
	}
	n := 0
	for _, b := range suffix[:width] {
		n = n<<8 | int(b)
	}
	if n > maxMessage {
		return 0, errBER
	}
	return n, nil
}

func readMessage(r io.Reader) ([]byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:2]); err != nil {
		return nil, err
	}
	if h[0] != 0x30 {
		return nil, errBER
	}
	width := 0
	if h[1] >= 128 {
		width = int(h[1] & 0x7f)
		if width == 0 || width > 3 {
			return nil, errBER
		}
		if _, err := io.ReadFull(r, h[2:2+width]); err != nil {
			return nil, err
		}
	}
	length, err := lengthOf(h[1], h[2:2+width])
	if err != nil {
		return nil, err
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

// The decoder descends only through fixed LDAP structures, with no recursive BER decoding.
type cursor []byte

func (c *cursor) next() (byte, cursor, error) {
	b := *c
	if len(b) < 2 || b[0]&0x1f == 0x1f {
		return 0, nil, errBER
	}
	n, err := lengthOf(b[1], b[2:])
	offset := 2
	if b[1] >= 128 {
		offset += int(b[1] & 0x7f)
	}
	if err != nil || n > len(b)-offset {
		return 0, nil, errBER
	}
	*c = b[offset+n:]
	return b[0], b[offset : offset+n], nil
}

func (c *cursor) take(expected byte) (cursor, error) {
	tag, value, err := c.next()
	if err != nil || tag != expected {
		return nil, errBER
	}
	return value, nil
}
