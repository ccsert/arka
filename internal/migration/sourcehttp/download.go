package sourcehttp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

type sourceOriginKey struct{}

type assetTransport struct {
	direct, public http.RoundTripper
	timeout        time.Duration
}

func (t *assetTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	origin, _ := req.Context().Value(sourceOriginKey{}).(*url.URL)
	if origin == nil {
		return nil, errors.New("migration asset request is missing its origin")
	}
	transport := t.direct
	localRedirect := loopbackHost(origin.Hostname()) && loopbackHost(req.URL.Hostname())
	if !SameOrigin(origin, req.URL) && !localRedirect {
		transport = t.public
	}
	ctx, cancel := context.WithCancel(req.Context())
	resp, err := transport.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &idleBody{ReadCloser: resp.Body, timeout: t.timeout, cancel: cancel}
	return resp, nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

func sourceProxy(req *http.Request) (*url.URL, error) {
	if loopbackHost(req.URL.Hostname()) {
		return nil, nil
	}
	return http.ProxyFromEnvironment(req)
}

func dialSource(ctx context.Context, network, address string, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
		return dial(ctx, network, address)
	}
	conn, err := dial(ctx, network, net.JoinHostPort("127.0.0.1", port))
	if err == nil || ctx.Err() != nil {
		return conn, err
	}
	return dial(ctx, network, net.JoinHostPort("::1", port))
}

var reservedRedirectRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("168.63.129.16/32"), netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func publicRedirectIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, prefix := range reservedRedirectRanges {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !publicRedirectIP(ip) {
			return nil, errUnsafeRedirect
		}
	}
	var dial net.Dialer
	for _, ip := range ips {
		// Use the checked address directly. No second DNS lookup or proxy
		// gets to choose a different destination for the actual connection.
		conn, err := dial.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
	}
	return nil, errors.New("no reachable public migration redirect address")
}

var errAssetReadStalled = errors.New("migration asset response body stalled")

type idleBody struct {
	io.ReadCloser
	cancel  context.CancelFunc
	timeout time.Duration
	stalled bool
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.stalled {
		return 0, errAssetReadStalled
	}
	if len(p) == 0 {
		return 0, nil
	}
	expired := make(chan struct{})
	watchdog := time.AfterFunc(b.timeout, func() {
		b.cancel()
		close(expired)
	})
	var n int
	var err error
	for n == 0 && err == nil {
		n, err = b.ReadCloser.Read(p)
	}
	if !watchdog.Stop() {
		<-expired
		b.stalled = true
		return n, errAssetReadStalled
	}
	return n, err
}

func (b *idleBody) Close() error {
	defer b.cancel()
	return b.ReadCloser.Close()
}
