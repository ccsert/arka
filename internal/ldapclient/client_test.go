package ldapclient

import (
	"context"
	"encoding/asn1"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/testutil/ldaptest"
)

func TestAuthenticationTransports(t *testing.T) {
	for _, mode := range []string{"", "ldaps", "starttls"} {
		t.Run(mode, func(t *testing.T) {
			const injection = "admin)(|(uid=*"
			const userDN = "uid=alice," + ldaptest.Base
			cfg := Config{
				URL: ldaptest.Start(t, ldaptest.Options{Mode: mode, Search: func(base string, scope int, filter asn1.RawValue) []ldaptest.Entry {
					if scope == 0 {
						return []ldaptest.Entry{{DN: base}}
					}
					attr, value := ldaptest.Assertion(filter)
					switch {
					case base == "ou=groups,"+ldaptest.Base && attr == "member" && value == userDN:
						return []ldaptest.Entry{{DN: "cn=ops," + ldaptest.Base, Attrs: map[string][]string{"cn": {"Operations"}}}}
					case attr != "uid" || value == injection:
						return nil
					case value == "ambiguous":
						return []ldaptest.Entry{{DN: userDN}, {DN: "uid=bob," + ldaptest.Base}}
					case value == "alice":
						return []ldaptest.Entry{{DN: userDN, Attrs: map[string][]string{
							"uid": {"alice"}, "cn": {"Alice"}, "mail": {"alice@example.org"}, "memberOf": {"CN=Ops," + ldaptest.Base},
						}}}
					}
					return nil
				}}),
				StartTLS: mode == "starttls", InsecureSkipVerify: true,
				BindDN: ldaptest.BindDN, BindPassword: ldaptest.BindPassword, UserBaseDN: ldaptest.Base,
				UserFilter: "(uid=%s)", GroupBaseDN: "ou=groups," + ldaptest.Base, GroupFilter: "(member=%s)",
			}
			if err := TestConnection(context.Background(), cfg); err != nil {
				t.Fatal(err)
			}
			identity, err := Authenticate(context.Background(), cfg, "alice", ldaptest.UserPassword)
			if err != nil || identity.DN != userDN || identity.DisplayName != "Alice" || identity.Email != "alice@example.org" ||
				!slices.Equal(identity.Groups, []string{"CN=Ops," + ldaptest.Base, "Operations"}) {
				t.Fatalf("identity=%+v err=%v", identity, err)
			}
			for _, tc := range [][2]string{{"alice", "wrong"}, {"alice", ""}, {"ambiguous", ldaptest.UserPassword}, {injection, ldaptest.UserPassword}} {
				if _, err := Authenticate(context.Background(), cfg, tc[0], tc[1]); !errors.Is(err, ErrInvalidCredentials) {
					t.Fatalf("expected invalid credentials for %q, got %v", tc[0], err)
				}
			}
			if mode != "" {
				cfg.InsecureSkipVerify = false
				if err := TestConnection(context.Background(), cfg); err == nil {
					t.Fatal("untrusted TLS certificate was accepted")
				}
			}
		})
	}
}

func TestFilterEscapingAndBounds(t *testing.T) {
	const injection = "admin)(|(uid=*"
	if got := EscapeFilter(injection); got != "admin\\29\\28|\\28uid=\\2a" {
		t.Fatalf("escaped value was %q", got)
	}
	encoded, err := encodeFilter("(uid=%s)", func(string) string { return injection })
	if err != nil {
		t.Fatal(err)
	}
	var filter asn1.RawValue
	if _, err := asn1.Unmarshal(encoded, &filter); err != nil {
		t.Fatal(err)
	}
	if attr, value := ldaptest.Assertion(filter); attr != "uid" || value != injection {
		t.Fatalf("assertion = (%q, %q)", attr, value)
	}
	for _, invalid := range []string{"(!(a=b)(c=d))", "(&)", "(uid=\\zz)", strings.Repeat("(!", 16) + "(a=b)" + strings.Repeat(")", 16)} {
		if _, err := encodeFilter(invalid, nil); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
	if _, err := encodeFilter("(&(|(uid=alice)(mail=al*e@example.org))(!(cn=*)))", nil); err != nil {
		t.Fatal(err)
	}
}
