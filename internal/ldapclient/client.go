package ldapclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	DefaultUserFilter  = "(|(uid=%s)(sAMAccountName=%s)(mail=%s))"
	DefaultGroupFilter = "(|(member=%s)(uniqueMember=%s)(memberUid=%s))"
	startTLSOID        = "1.3.6.1.4.1.1466.20037"
)

type Config struct {
	URL                                      string
	StartTLS, InsecureSkipVerify             bool
	BindDN, BindPassword                     string
	UserBaseDN, UserFilter                   string
	UsernameAttr, DisplayNameAttr, EmailAttr string
	GroupBaseDN, GroupFilter, GroupNameAttr  string
}

type UserIdentity struct {
	DN, Username, DisplayName, Email string
	Groups                           []string
}

type client struct {
	conn net.Conn
	id   int
}

type entry struct {
	dn    string
	attrs map[string][]string
}

func (e entry) first(attr string) string {
	if values := e.attrs[strings.ToLower(attr)]; len(values) != 0 {
		return values[0]
	}
	return ""
}

var ErrInvalidCredentials = errors.New("invalid LDAP credentials")

func parseURL(cfg Config) (*url.URL, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.Hostname() == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") ||
		(cfg.StartTLS && u.Scheme != "ldap") {
		return nil, errors.New("expected an LDAP or LDAPS server URL without credentials or a search path")
	}
	return u, nil
}

func (cfg Config) defaults() Config {
	if cfg.UserFilter == "" {
		cfg.UserFilter = DefaultUserFilter
	}
	if cfg.GroupFilter == "" {
		cfg.GroupFilter = DefaultGroupFilter
	}
	if cfg.UsernameAttr == "" {
		cfg.UsernameAttr = "uid"
	}
	if cfg.DisplayNameAttr == "" {
		cfg.DisplayNameAttr = "cn"
	}
	if cfg.EmailAttr == "" {
		cfg.EmailAttr = "mail"
	}
	if cfg.GroupNameAttr == "" {
		cfg.GroupNameAttr = "cn"
	}
	return cfg
}

func ValidateConfig(cfg Config) error {
	cfg = cfg.defaults()
	if _, err := parseURL(cfg); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.UserBaseDN) == "" || len(cfg.UserBaseDN) > 8192 || len(cfg.GroupBaseDN) > 8192 || len(cfg.BindDN) > 8192 {
		return errors.New("invalid LDAP base or bind DN")
	}
	for _, attr := range []string{cfg.UsernameAttr, cfg.DisplayNameAttr, cfg.EmailAttr, cfg.GroupNameAttr} {
		if !validAttribute(attr) {
			return errors.New("invalid LDAP attribute name")
		}
	}
	for _, filter := range []string{cfg.UserFilter, cfg.GroupFilter} {
		if !strings.Contains(filter, "%s") {
			return errors.New("LDAP search filter must contain a %s placeholder")
		}
		if _, err := encodeFilter(filter, func(string) string { return "placeholder" }); err != nil {
			return err
		}
	}
	return nil
}

func withClient(ctx context.Context, cfg Config, use func(*client) error) error {
	u, err := parseURL(cfg)
	if err != nil {
		return err
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "389"
		if u.Scheme == "ldaps" {
			port = "636"
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	c := &client{conn: conn}
	if cfg.StartTLS {
		if err := c.requestResult(0x77, 0x78, tlv(0x80, []byte(startTLSOID))); err != nil {
			return fmt.Errorf("LDAP StartTLS: %w", err)
		}
	}
	if cfg.StartTLS || u.Scheme == "ldaps" {
		secured := tls.Client(conn, &tls.Config{
			ServerName: host, MinVersion: tls.VersionTLS12, InsecureSkipVerify: cfg.InsecureSkipVerify,
		})
		if err := secured.HandshakeContext(ctx); err != nil {
			return err
		}
		c.conn = secured
	}
	defer func() { _ = c.send(0x42) }()
	return use(c)
}

func Authenticate(ctx context.Context, cfg Config, username, password string) (UserIdentity, error) {
	if strings.TrimSpace(username) == "" || password == "" || len(username) > 4096 || len(password) > 8192 {
		return UserIdentity{}, ErrInvalidCredentials
	}
	cfg = cfg.defaults()
	if err := ValidateConfig(cfg); err != nil {
		return UserIdentity{}, err
	}
	var identity UserIdentity
	err := withClient(ctx, cfg, func(c *client) error {
		if err := c.bindService(cfg); err != nil {
			return err
		}
		filter, err := encodeFilter(cfg.UserFilter, func(string) string { return username })
		if err != nil {
			return err
		}
		entries, err := c.search(cfg.UserBaseDN, 2, 2, filter, cfg.UsernameAttr, cfg.DisplayNameAttr, cfg.EmailAttr, "memberOf")
		if err != nil {
			return err
		}
		if len(entries) != 1 || strings.TrimSpace(entries[0].dn) == "" {
			return ErrInvalidCredentials
		}
		user := entries[0]
		name := strings.TrimSpace(user.first(cfg.UsernameAttr))
		if name == "" {
			return ErrInvalidCredentials
		}
		if err := c.bind(user.dn, password); err != nil {
			return err
		}
		groups := appendDistinct(nil, user.attrs["memberof"]...)
		if cfg.GroupBaseDN != "" {
			if err := c.bindService(cfg); err != nil {
				return err
			}
			filter, err := encodeFilter(cfg.GroupFilter, func(attr string) string {
				if strings.EqualFold(attr, "memberUid") {
					return name
				}
				return user.dn
			})
			if err != nil {
				return err
			}
			extra, err := c.search(cfg.GroupBaseDN, 2, 2048, filter, cfg.GroupNameAttr)
			if err != nil {
				return err
			}
			for _, group := range extra {
				groups = appendDistinct(groups, group.dn, group.first(cfg.GroupNameAttr))
			}
		}
		identity = UserIdentity{DN: user.dn, Username: name, DisplayName: user.first(cfg.DisplayNameAttr), Email: user.first(cfg.EmailAttr), Groups: groups}
		return nil
	})
	return identity, err
}

func appendDistinct(groups []string, values ...string) []string {
	for _, value := range values {
		if value != "" && !slices.ContainsFunc(groups, func(g string) bool { return strings.EqualFold(value, g) }) {
			groups = append(groups, value)
		}
	}
	return groups
}

func TestConnection(ctx context.Context, cfg Config) error {
	if err := ValidateConfig(cfg); err != nil {
		return err
	}
	return withClient(ctx, cfg, func(c *client) error {
		if cfg.BindDN != "" {
			if err := c.bindService(cfg); err != nil {
				return err
			}
		}
		entries, err := c.search(cfg.UserBaseDN, 0, 1, tlv(0x87, []byte("objectClass")), "1.1")
		if err != nil {
			return err
		}
		if len(entries) != 1 {
			return errors.New("LDAP user base DN is not readable")
		}
		return nil
	})
}

func (c *client) bindService(cfg Config) error {
	if cfg.BindDN == "" {
		return c.bind("", "")
	}
	if cfg.BindPassword == "" || len(cfg.BindPassword) > 8192 {
		return errors.New("LDAP service bind requires a password")
	}
	return c.bind(cfg.BindDN, cfg.BindPassword)
}

func (c *client) bind(dn, password string) error {
	return c.requestResult(0x60, 0x61, integer(0x02, 3), octet(dn), tlv(0x80, []byte(password)))
}

func (c *client) send(tag byte, parts ...[]byte) error {
	c.id++
	message := tlv(0x30, integer(0x02, c.id), tlv(tag, parts...))
	if len(message) > maxMessage {
		return errBER
	}
	n, err := c.conn.Write(message)
	if err == nil && n != len(message) {
		return io.ErrShortWrite
	}
	return err
}

func (c *client) receive() (byte, cursor, error) {
	received, err := readMessage(c.conn)
	if err != nil {
		return 0, nil, err
	}
	message := cursor(received)
	idBytes, err := message.take(0x02)
	if err != nil {
		return 0, nil, err
	}
	id, err := positiveInteger(idBytes)
	if err != nil || id != c.id {
		return 0, nil, errBER
	}
	return message.next()
}

func (c *client) requestResult(requestTag, responseTag byte, parts ...[]byte) error {
	if err := c.send(requestTag, parts...); err != nil {
		return err
	}
	tag, value, err := c.receive()
	if err != nil {
		return err
	}
	if tag != responseTag {
		return errBER
	}
	return result(value)
}

func result(value cursor) error {
	b, err := value.take(0x0a)
	if err != nil {
		return err
	}
	code, err := positiveInteger(b)
	if err != nil {
		return err
	}
	for range 2 {
		if _, err := value.take(0x04); err != nil {
			return err
		}
	}
	switch code {
	case 0:
		return nil
	case 49:
		return ErrInvalidCredentials
	default:
		// Do not expose server-controlled diagnostics or DNs.
		return fmt.Errorf("LDAP result code %d", code)
	}
}
