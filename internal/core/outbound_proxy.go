package core

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

type outboundProxyConfig struct {
	url, username, password string
}

func (c outboundProxyConfig) parse() (*url.URL, error) {
	u, err := url.Parse(c.url)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, domain.InvalidInput("proxyUrl must be a valid outbound proxy address")
	}
	if u.User != nil {
		return nil, domain.InvalidInput("proxyUrl cannot contain inline credentials; use proxyUsername and proxyPassword")
	}
	if (u.Path != "" && u.Path != "/") || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, domain.InvalidInput("proxyUrl cannot contain a path, query, or fragment")
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return nil, domain.InvalidInput("proxyUrl has an invalid port")
		}
	}
	switch u.Scheme {
	case "http", "https":
		if strings.Contains(c.username, ":") {
			return nil, domain.InvalidInput("proxyUsername cannot contain a colon for HTTP proxy authentication")
		}
	case "socks5", "socks5h":
		if c.hasAuth() && (len(c.username) == 0 || len(c.username) > 255 || len(c.password) == 0 || len(c.password) > 255) {
			return nil, domain.InvalidInput("SOCKS5 proxy authentication requires a username and password of 1 to 255 bytes each")
		}
	default:
		return nil, domain.InvalidInput("proxyUrl scheme must be http, https, socks5, or socks5h")
	}
	return u, nil
}

func (c outboundProxyConfig) hasAuth() bool { return c.username != "" || c.password != "" }

func prepareOutboundProxy(upstream *domain.UpstreamConfig, clearAuth bool) error {
	if clearAuth || upstream.ProxyURL == "" {
		upstream.ProxyUsername, upstream.ProxyPassword = "", ""
	}
	if upstream.ProxyURL == "" {
		return nil
	}
	_, err := (outboundProxyConfig{upstream.ProxyURL, upstream.ProxyUsername, upstream.ProxyPassword}).parse()
	return err
}

func patchUpstream(previous *domain.UpstreamConfig, in UpdateRepositoryInput) (*domain.UpstreamConfig, error) {
	upstream := *in.Upstream
	if upstream.URL == "" {
		originOptions := upstream
		originOptions.ProxyURL, originOptions.ProxyUsername, originOptions.ProxyPassword = "", "", ""
		if !reflect.DeepEqual(originOptions, domain.UpstreamConfig{}) {
			return nil, domain.InvalidInput("upstream.url is required when setting origin options")
		}
		if previous == nil || previous.URL == "" {
			return nil, domain.InvalidInput("proxy repository requires upstream.url")
		}
		upstream = *previous
		upstream.ProxyURL, upstream.ProxyUsername, upstream.ProxyPassword = in.Upstream.ProxyURL, in.Upstream.ProxyUsername, in.Upstream.ProxyPassword
	}

	if previous != nil {
		if upstream.Password == "" {
			upstream.Password = previous.Password
		}
		if upstream.BearerToken == "" {
			upstream.BearerToken = previous.BearerToken
		}
		if in.PreserveProxyURL {
			upstream.ProxyURL = previous.ProxyURL
		}
		if in.PreserveProxyUsername {
			upstream.ProxyUsername = previous.ProxyUsername
		}
		if upstream.ProxyPassword == "" {
			upstream.ProxyPassword = previous.ProxyPassword
		}
	}
	if err := prepareOutboundProxy(&upstream, in.ClearProxyAuth); err != nil {
		return nil, err
	}
	return &upstream, nil
}

type outboundProxyTransportKey struct {
	outboundProxyConfig
	publicTargetsOnly bool
}

type outboundProxyPool struct {
	policy     ProxyPolicyProvider
	system     SystemProxyProvider
	mu         sync.Mutex
	transports map[outboundProxyTransportKey]*http.Transport
	closed     bool
}

func (p *outboundProxyPool) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for _, transport := range p.transports {
		transport.CloseIdleConnections()
	}
	p.transports = nil
}

func (p *outboundProxyPool) client(base *http.Client, u *domain.UpstreamConfig, publicOnly bool) (*http.Client, error) {
	return p.clientForRepository(base, domain.Repository{Type: domain.RepoTypeProxy, Upstream: u}, publicOnly)
}

// clientForRepository accepts a full policy snapshot when the repository reader supplies it.
func (p *outboundProxyPool) clientForRepository(base *http.Client, repo domain.Repository, publicOnly bool) (*http.Client, error) {
	u := repo.Upstream
	policy := p.settings(repo)
	if policy.OutboundBlocked {
		return nil, blockedError()
	}
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	origin, err := url.Parse(u.URL)
	if err != nil || origin.Hostname() == "" || origin.User != nil || (origin.Scheme != "https" && origin.Scheme != "http") {
		return nil, domain.InvalidInput("invalid upstream URL")
	}
	client := *base
	if client.Jar != nil {
		client.Jar = originJar{origin, client.Jar}
	}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := redirectPolicy(policy.AllowedRedirectHosts, req, via); err != nil {
			return err
		}
		if !sameOrigin(via[len(via)-1].URL, req.URL) || via[len(via)-1].Context().Value(outboundHop{}) == true {
			*req = *req.WithContext(context.WithValue(req.Context(), outboundHop{}, true))
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	client.Transport = &egressTransport{pool: p, base: base, origin: origin, upstream: u, policy: policy, publicReference: publicOnly}
	return &client, nil
}

func (p *outboundProxyPool) transport(base *http.Client, config outboundProxyConfig, publicOnly bool) (http.RoundTripper, error) {
	key := outboundProxyTransportKey{config, publicOnly}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, domain.InvalidState("outbound proxy transport pool is closed")
	}
	transport := p.transports[key]
	if transport == nil {
		var proxy *url.URL
		if config.url != "" {
			var err error
			proxy, err = config.parse()
			if err != nil {
				return nil, err
			}
		}
		template, ok := base.Transport.(*http.Transport)
		if !ok {
			if base.Transport != nil && proxy == nil && !publicOnly {
				return base.Transport, nil
			}
			template = http.DefaultTransport.(*http.Transport)
		}
		transport = template.Clone()
		transport.MaxIdleConns = 8
		transport.IdleConnTimeout = 60 * time.Second
		transport.Proxy = nil
		roots, err := outboundRoots()
		if err != nil {
			return nil, err
		}
		if roots != nil {
			if transport.TLSClientConfig == nil {
				transport.TLSClientConfig = &tls.Config{}
			}
			transport.TLSClientConfig.RootCAs = roots
		}
		if proxy != nil {
			switch proxy.Scheme {
			case "http", "https":
				if config.hasAuth() {
					// net/http uses the proxy URL's userinfo to authenticate forward requests.
					proxy.User = url.UserPassword(config.username, config.password)
					transport.ProxyConnectHeader = config.authorizationHeader()
					transport.GetProxyConnectHeader = nil
				}
				transport.Proxy = http.ProxyURL(proxy)
			case "socks5", "socks5h":
				transport.Proxy = nil
				transport.DialContext = config.socksDialer(proxyAddress(proxy, "1080"))
				transport.DialTLS, transport.DialTLSContext = nil, nil
			}
		}
		if publicOnly {
			// Keep transport TLS tied to the original URL, while forcing CONNECT to use a vetted IP.
			dial := transport.DialContext
			if dial == nil {
				dial = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
			}
			if transport.Proxy != nil {
				dial = config.httpTunnelDialer(proxy, transport.TLSClientConfig)
			}
			transport.Proxy = nil
			transport.DialTLS, transport.DialTLSContext = nil, nil
			transport.DialContext = func(ctx context.Context, network, target string) (net.Conn, error) {
				return dialPublicTargets(ctx, network, target, dial)
			}
		}

		const maxTransports = 64
		if p.transports == nil {
			p.transports = make(map[outboundProxyTransportKey]*http.Transport)
		}
		if len(p.transports) >= maxTransports {
			for key, idle := range p.transports {
				idle.CloseIdleConnections()
				delete(p.transports, key)
				break
			}
		}
		p.transports[key] = transport
	}
	return transport, nil
}

func (c outboundProxyConfig) authorizationHeader() http.Header {
	if !c.hasAuth() {
		return nil
	}
	authorization := "Basic " + base64.StdEncoding.EncodeToString([]byte(c.username+":"+c.password))
	return http.Header{"Proxy-Authorization": {authorization}}
}

func proxyAddress(proxy *url.URL, fallbackPort string) string {
	port := proxy.Port()
	if port == "" {
		port = fallbackPort
	}
	return net.JoinHostPort(proxy.Hostname(), port)
}

func proxyTunnel(ctx context.Context, conn net.Conn, negotiate func() error) error {
	// Closing the socket interrupts a negotiation blocked on a proxy read/write.
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		close(closed)
	})
	err := negotiate()
	if !stop() {
		<-closed
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
	}
	return err
}

func (c outboundProxyConfig) socksDialer(proxy string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, target string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		dialer := net.Dialer{}
		conn, err := dialer.DialContext(ctx, network, proxy)
		if err != nil {
			return nil, err
		}
		if err := proxyTunnel(ctx, conn, func() error { return c.negotiateSOCKS(conn, target) }); err != nil {
			return nil, err
		}
		return conn, nil
	}
}

func (c outboundProxyConfig) httpTunnelDialer(proxy *url.URL, template *tls.Config) func(context.Context, string, string) (net.Conn, error) {
	var dial func(context.Context, string, string) (net.Conn, error)
	var address string
	if proxy.Scheme == "https" {
		config := &tls.Config{}
		if template != nil {
			config = template.Clone()
		}
		config.ServerName = proxy.Hostname()
		config.NextProtos = []string{"http/1.1"}
		dialer := tls.Dialer{Config: config}
		dial, address = dialer.DialContext, proxyAddress(proxy, "443")
	} else {
		dialer := net.Dialer{}
		dial, address = dialer.DialContext, proxyAddress(proxy, "80")
	}
	return func(ctx context.Context, network, target string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		err = proxyTunnel(ctx, conn, func() error {
			req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target, Header: c.authorizationHeader()}
			if err := req.Write(conn); err != nil {
				return err
			}
			// The tunneled TLS server waits for the client hello.
			br := bufio.NewReader(io.LimitReader(conn, 1<<20))
			res, err := http.ReadResponse(br, req)
			if err != nil {
				return err
			}
			if res.StatusCode != http.StatusOK {
				return errors.New("HTTP proxy rejected the upstream tunnel")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		return conn, nil
	}
}

func (c outboundProxyConfig) negotiateSOCKS(conn io.ReadWriter, target string) error {
	const (
		version      = 5
		noAuth       = 0
		passwordAuth = 2
		authVersion  = 1
	)
	method := byte(noAuth)
	if c.hasAuth() {
		method = passwordAuth
	}
	if _, err := conn.Write([]byte{version, 1, method}); err != nil {
		return err
	}
	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return err
	}
	if choice != [2]byte{version, method} {
		return errors.New("SOCKS5 proxy rejected the configured authentication method")
	}
	if method == passwordAuth {
		credentials := append([]byte{authVersion, byte(len(c.username))}, c.username...)
		credentials = append(credentials, byte(len(c.password)))
		credentials = append(credentials, c.password...)
		if _, err := conn.Write(credentials); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, choice[:]); err != nil {
			return err
		}
		if choice != [2]byte{authVersion, 0} {
			return errors.New("SOCKS5 proxy authentication failed")
		}
	}

	host, portText, err := net.SplitHostPort(target)
	if err != nil {
		return err
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return err
	}
	request := []byte{version, 1, 0} // CONNECT, reserved
	switch ip := net.ParseIP(host); {
	case ip.To4() != nil:
		request = append(append(request, 1), ip.To4()...)
	case ip.To16() != nil:
		request = append(append(request, 4), ip.To16()...)
	case len(host) > 0 && len(host) <= 255:
		request = append(append(request, 3, byte(len(host))), host...)
	default:
		return errors.New("invalid SOCKS5 target hostname")
	}
	if _, err := conn.Write(binary.BigEndian.AppendUint16(request, uint16(port))); err != nil {
		return err
	}
	var reply [4]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply[0] != version || reply[2] != 0 || reply[1] != 0 {
		return errors.New("SOCKS5 proxy could not connect to the upstream")
	}
	var addressSize int64
	switch reply[3] {
	case 1:
		addressSize = 4
	case 4:
		addressSize = 16
	case 3:
		if _, err := io.ReadFull(conn, choice[:1]); err != nil {
			return err
		}
		addressSize = int64(choice[0])
	default:
		return errors.New("SOCKS5 proxy returned an invalid address type")
	}
	_, err = io.CopyN(io.Discard, conn, addressSize+2) // bound address and port
	return err
}
