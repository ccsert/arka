// Package ldaptest provides a small LDAP peer for in-process integration tests.
package ldaptest

import (
	"crypto/tls"
	"encoding/asn1"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	Base         = "dc=example,dc=org"
	BindDN       = "cn=service," + Base
	BindPassword = "directory-secret"
	UserPassword = "user-directory-secret"
)

type Entry struct {
	DN    string
	Attrs map[string][]string
}

type Options struct {
	Mode   string
	Search func(base string, scope int, filter asn1.RawValue) []Entry
}

func Start(t testing.TB, opts Options) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var tlsConfig *tls.Config
	if opts.Mode != "" {
		certServer := httptest.NewTLSServer(http.NotFoundHandler())
		tlsConfig = certServer.TLS.Clone()
		certServer.Close()
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
				serve(conn, opts, tlsConfig)
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close(); wg.Wait() })
	if opts.Mode == "ldaps" {
		return "ldaps://" + ln.Addr().String()
	}
	return "ldap://" + ln.Addr().String()
}

func serve(conn net.Conn, opts Options, tlsConfig *tls.Config) {
	if opts.Mode == "ldaps" {
		conn = tls.Server(conn, tlsConfig)
	}
	bound := false
	for {
		message, err := readPacket(conn)
		if err != nil {
			return
		}
		var id int
		rest, err := asn1.Unmarshal(message, &id)
		if err != nil {
			return
		}
		var op asn1.RawValue
		if _, err := asn1.Unmarshal(rest, &op); err != nil || op.Class != asn1.ClassApplication {
			return
		}
		reply := func(tag int, payload []byte) {
			_, _ = conn.Write(sequence(append(encode(id), encode(asn1.RawValue{
				Class: asn1.ClassApplication, Tag: tag, IsCompound: true, Bytes: payload,
			})...)))
		}
		switch op.Tag {
		case 0:
			var ver int
			var dn []byte
			var pass asn1.RawValue
			if rest, err = asn1.Unmarshal(op.Bytes, &ver); err != nil || ver != 3 {
				return
			}
			if rest, err = asn1.Unmarshal(rest, &dn); err != nil {
				return
			}
			if _, err = asn1.Unmarshal(rest, &pass); err != nil || pass.Tag != 0 {
				return
			}
			bound = string(dn) == BindDN && string(pass.Bytes) == BindPassword
			user := strings.HasPrefix(string(dn), "uid=") && string(pass.Bytes) == UserPassword
			if bound || user || (len(dn) == 0 && len(pass.Bytes) == 0) {
				reply(1, result(0))
			} else {
				reply(1, result(49))
			}
		case 2:
			return
		case 3:
			if !bound {
				reply(5, result(50))
				continue
			}
			var base []byte
			var scope asn1.Enumerated
			if rest, err = asn1.Unmarshal(op.Bytes, &base); err != nil {
				return
			}
			if rest, err = asn1.Unmarshal(rest, &scope); err != nil {
				return
			}
			var filter asn1.RawValue
			for range 5 { // derefAliases, size/time limits, typesOnly, filter
				rest, err = asn1.Unmarshal(rest, &filter)
				if err != nil {
					return
				}
			}
			for _, e := range opts.Search(string(base), int(scope), filter) {
				var attrs []byte
				for name, values := range e.Attrs {
					var encoded []byte
					for _, v := range values {
						encoded = append(encoded, octet(v)...)
					}
					set := encode(asn1.RawValue{Tag: asn1.TagSet, IsCompound: true, Bytes: encoded})
					attrs = append(attrs, sequence(append(octet(name), set...))...)
				}
				reply(4, append(octet(e.DN), sequence(attrs)...))
			}
			reply(5, result(0))
		case 23:
			if opts.Mode != "starttls" || string(op.Bytes) != "\x80\x161.3.6.1.4.1.1466.20037" {
				reply(24, result(2))
				return
			}
			reply(24, result(0))
			conn = tls.Server(conn, tlsConfig)
		default:
			return
		}
	}
}

func readPacket(r io.Reader) ([]byte, error) {
	var header [2]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	if header[0] != 0x30 {
		return nil, io.ErrUnexpectedEOF
	}
	n := int(header[1])
	if n >= 128 {
		width := n & 127
		if width < 1 || width > 3 {
			return nil, io.ErrUnexpectedEOF
		}
		encoded := make([]byte, width)
		if _, err := io.ReadFull(r, encoded); err != nil {
			return nil, err
		}
		n = 0
		for _, b := range encoded {
			n = n<<8 | int(b)
		}
	}
	if n > 1<<20 {
		return nil, io.ErrUnexpectedEOF
	}
	body := make([]byte, n)
	_, err := io.ReadFull(r, body)
	return body, err
}

func encode(v any) []byte {
	out, err := asn1.Marshal(v)
	if err != nil {
		panic(err)
	}
	return out
}
func octet(s string) []byte { return encode([]byte(s)) }
func sequence(b []byte) []byte {
	return encode(asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: b})
}
func result(code int) []byte { return append(encode(asn1.Enumerated(code)), 4, 0, 4, 0) }

// Assertion returns the attribute and value of a simple equality filter.
func Assertion(filter asn1.RawValue) (string, string) {
	if filter.Class != asn1.ClassContextSpecific || filter.Tag != 3 {
		return "", ""
	}
	var attr, value []byte
	rest, err := asn1.Unmarshal(filter.Bytes, &attr)
	if err != nil {
		return "", ""
	}
	if _, err := asn1.Unmarshal(rest, &value); err != nil {
		return "", ""
	}
	return string(attr), string(value)
}
