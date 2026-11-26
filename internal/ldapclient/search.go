package ldapclient

import "strings"

func (c *client) search(base string, scope, size int, filter []byte, attrs ...string) ([]entry, error) {
	var requested [][]byte
	seen := make(map[string]bool)
	for _, attr := range attrs {
		key := strings.ToLower(attr)
		if !seen[key] {
			seen[key] = true
			requested = append(requested, octet(attr))
		}
	}
	if err := c.send(0x63, octet(base), integer(0x0a, scope), integer(0x0a, 0),
		integer(0x02, size), integer(0x02, 5), tlv(0x01, []byte{0}), filter, tlv(0x30, requested...)); err != nil {
		return nil, err
	}
	var entries []entry
	var bytesRead int
	for {
		tag, value, err := c.receive()
		if err != nil {
			return nil, err
		}
		switch tag {
		case 0x65:
			return entries, result(value)
		case 0x64:
			bytesRead += len(value)
			if len(entries) >= size || bytesRead > 8*maxMessage {
				return nil, errBER
			}
			row, err := readEntry(value)
			if err != nil {
				return nil, err
			}
			entries = append(entries, row)
		default:
			// Do not chase referrals or accept partial search results.
			return nil, errBER
		}
	}
}

func readEntry(body cursor) (entry, error) {
	dn, err := body.take(0x04)
	if err != nil {
		return entry{}, err
	}
	attrs, err := body.take(0x30)
	if err != nil || len(body) != 0 {
		return entry{}, errBER
	}
	out := entry{dn: string(dn), attrs: make(map[string][]string)}
	for len(attrs) != 0 {
		attr, err := attrs.take(0x30)
		if err != nil {
			return entry{}, err
		}
		key, err := attr.take(0x04)
		if err != nil {
			return entry{}, err
		}
		values, err := attr.take(0x31)
		if err != nil || len(attr) != 0 {
			return entry{}, errBER
		}
		name := strings.ToLower(string(key))
		for len(values) != 0 {
			value, err := values.take(0x04)
			if err != nil {
				return entry{}, err
			}
			out.attrs[name] = append(out.attrs[name], string(value))
		}
	}
	return out, nil
}
