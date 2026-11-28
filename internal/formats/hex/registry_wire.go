package hex

import (
	"encoding/binary"
	"errors"
	"iter"
)

// Registry v2 uses protobuf's varint and length-delimited fields. Keep the
// schema mapping with the Hex driver and preserve unknown upstream release fields.
const (
	wireVarint = 0
	wireBytes  = 2
)

var errRegistryWire = errors.New("invalid Hex registry protobuf")

type wireField struct {
	number uint64
	kind   uint64
	value  uint64
	bytes  []byte
	raw    []byte
}

func wireFields(data []byte) iter.Seq2[wireField, error] {
	return func(yield func(wireField, error) bool) {
		for len(data) > 0 {
			field, rest, err := nextWireField(data)
			if !yield(field, err) || err != nil {
				return
			}
			data = rest
		}
	}
}

func nextWireField(data []byte) (wireField, []byte, error) {
	tag, n := binary.Uvarint(data)
	if n <= 0 || tag>>3 == 0 || tag>>3 >= 1<<29 {
		return wireField{}, nil, errRegistryWire
	}
	f := wireField{number: tag >> 3, kind: tag & 7}
	end := n
	switch f.kind {
	case wireVarint:
		value, m := binary.Uvarint(data[n:])
		if m <= 0 {
			return wireField{}, nil, errRegistryWire
		}
		f.value = value
		end += m
	case wireBytes:
		length, m := binary.Uvarint(data[n:])
		if m <= 0 || length > uint64(len(data)-n-m) {
			return wireField{}, nil, errRegistryWire
		}
		end = n + m + int(length)
		f.bytes = data[n+m : end]
	case 1:
		end += 8
	case 5:
		end += 4
	default:
		return wireField{}, nil, errRegistryWire
	}
	if end > len(data) {
		return wireField{}, nil, errRegistryWire
	}
	f.raw = data[:end]
	return f, data[end:], nil
}

func appendWireBytes(dst []byte, field uint64, value []byte) []byte {
	dst = binary.AppendUvarint(dst, field<<3|wireBytes)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendWireString(dst []byte, field uint64, value string) []byte {
	dst = binary.AppendUvarint(dst, field<<3|wireBytes)
	dst = binary.AppendUvarint(dst, uint64(len(value)))
	return append(dst, value...)
}

func appendWireVarint(dst []byte, field, value uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(dst, field<<3|wireVarint), value)
}

func appendWireIndexes(dst []uint64, f wireField) ([]uint64, error) {
	switch f.kind {
	case wireVarint:
		return append(dst, f.value), nil
	case wireBytes:
		for data := f.bytes; len(data) > 0; {
			index, n := binary.Uvarint(data)
			if n <= 0 {
				return nil, errRegistryWire
			}
			dst, data = append(dst, index), data[n:]
		}
		return dst, nil
	default:
		return nil, errRegistryWire
	}
}
