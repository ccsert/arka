package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
	"github.com/ccsert/arka/internal/spi"
)

func TestOutboundHTTPProxyAndConnect(t *testing.T) {
	originHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Authorization") != "" {
			t.Error("credentials reached an unintended origin")
		}
		_, _ = io.WriteString(w, "origin body")
	})
	httpOrigin := httptest.NewServer(originHandler)
	defer httpOrigin.Close()
	tlsOrigin := httptest.NewTLSServer(originHandler)
	defer tlsOrigin.Close()

	for _, encrypted := range []bool{false, true} {
		name := "http"
		if encrypted {
			name = "https"
		}
		t.Run(name, func(t *testing.T) {
			seen := make(chan string, 4)
			const publicAddress = "8.8.8.8:443"
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("Proxy-Authorization"); got != "Basic dXNlcjpwYXNz" {
					w.WriteHeader(http.StatusProxyAuthRequired)
					t.Errorf("unexpected proxy authorization %q", got)
					return
				}
				if r.Method == http.MethodConnect {
					destination := r.Host
					if destination == publicAddress {
						seen <- destination
						destination = strings.TrimPrefix(tlsOrigin.URL, "https://")
					} else {
						seen <- r.Method
					}
					upstream, err := net.DialTimeout("tcp", destination, time.Second)
					if err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					defer upstream.Close()
					conn, rw, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
					_ = rw.Flush()
					done := make(chan struct{})
					go func() {
						defer close(done)
						_, _ = io.Copy(upstream, rw)
						_ = upstream.Close()
					}()
					_, _ = io.Copy(conn, upstream)
					_ = conn.Close()
					<-done
					return
				}
				seen <- r.Method
				out := r.Clone(r.Context())
				out.RequestURI = ""
				out.Header.Del("Proxy-Authorization")
				resp, err := http.DefaultTransport.RoundTrip(out)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				defer resp.Body.Close()
				w.WriteHeader(resp.StatusCode)
				_, _ = io.Copy(w, resp.Body)
			})
			proxy := httptest.NewUnstartedServer(handler)
			if encrypted {
				proxy.StartTLS()
			} else {
				proxy.Start()
			}
			defer proxy.Close()
			k := NewKernel(KernelOptions{})
			k.httpClient = tlsOrigin.Client()
			defer func() { _ = k.Shutdown(context.Background()) }()

			for _, tc := range []struct{ target, method string }{{httpOrigin.URL, http.MethodGet}, {tlsOrigin.URL, http.MethodConnect}} {
				repo := domain.Repository{Upstream: &domain.UpstreamConfig{
					URL: tc.target, ProxyURL: proxy.URL, ProxyUsername: "user", ProxyPassword: "pass",
				}}
				res, err := k.FetchUpstreamWithOptions(context.Background(), repo, "demo", spi.UpstreamFetchOptions{
					Headers: http.Header{"Proxy-Authorization": {"must not be passed through"}},
				})
				if err != nil {
					t.Fatal(err)
				}
				body, err := io.ReadAll(res.Body)
				_ = res.Body.Close()
				if err != nil || res.StatusCode != 200 || string(body) != "origin body" {
					t.Fatalf("got status=%d body=%q err=%v", res.StatusCode, body, err)
				}
				select {
				case method := <-seen:
					if method != tc.method {
						t.Errorf("proxy saw %s, want %s", method, tc.method)
					}
				default:
					t.Error("the request did not pass through the configured proxy")
				}
			}

			// Force TLS verification of the original reference name independently of the pinned IP.
			upstreamTransport := tlsOrigin.Client().Transport.(*http.Transport).Clone()
			upstreamTransport.TLSClientConfig.ServerName = "example.com"
			publicKernel := NewKernel(KernelOptions{UpstreamHTTPClient: &http.Client{Transport: upstreamTransport, Timeout: 5 * time.Second}})
			defer func() { _ = publicKernel.Shutdown(context.Background()) }()
			repo := domain.Repository{Upstream: &domain.UpstreamConfig{
				URL: httpOrigin.URL, ProxyURL: proxy.URL, ProxyUsername: "user", ProxyPassword: "pass",
				BearerToken: "same-origin-only",
			}}
			pinned, err := publicKernel.FetchUpstreamWithOptions(context.Background(), repo, "demo", spi.UpstreamFetchOptions{
				Reference: "https://" + publicAddress + "/demo",
			})
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(pinned.Body)
			_ = pinned.Body.Close()
			if err != nil || string(body) != "origin body" {
				t.Fatalf("public reference body=%q err=%v", body, err)
			}
			select {
			case target := <-seen:
				if target != publicAddress {
					t.Fatalf("proxy tunnel was not pinned to a vetted public IP: %s", target)
				}
			default:
				t.Fatal("public reference bypassed outbound proxy")
			}

			_, err = publicKernel.FetchUpstreamWithOptions(context.Background(), repo, "demo", spi.UpstreamFetchOptions{Reference: tlsOrigin.URL})
			if !domain.IsCode(err, domain.ErrCodeUpstreamError) || len(seen) != 0 {
				t.Fatalf("private cross-origin reference reached the proxy, err=%v", err)
			}
		})
	}
}

type socksTranscript struct {
	io.Reader
	io.Writer
}

func TestSOCKS5Handshake(t *testing.T) {
	for _, tc := range []struct {
		target  string
		address []byte
	}{
		{"127.0.0.1:443", []byte{1, 127, 0, 0, 1}},
		{"[2001:db8::1]:443", []byte{4, 0x20, 1, 0x0d, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1}},
		{"repo.invalid:443", append([]byte{3, 12}, "repo.invalid"...)},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var sent bytes.Buffer
			reply := []byte{5, 2, 1, 0, 5, 0, 0, 3, 1, 'x', 0, 0}
			cfg := outboundProxyConfig{username: "u", password: "p"}
			if err := cfg.negotiateSOCKS(socksTranscript{bytes.NewReader(reply), &sent}, tc.target); err != nil {
				t.Fatal(err)
			}
			want := append([]byte{5, 1, 2, 1, 1, 'u', 1, 'p', 5, 1, 0}, tc.address...)
			want = append(want, 1, 187)
			if !bytes.Equal(sent.Bytes(), want) {
				t.Errorf("SOCKS5 handshake = %v, want %v", sent.Bytes(), want)
			}
		})
	}

	var sent bytes.Buffer
	noAuth := []byte{5, 0, 5, 0, 0, 1, 127, 0, 0, 1, 0, 0}
	if err := (outboundProxyConfig{}).negotiateSOCKS(socksTranscript{bytes.NewReader(noAuth), &sent}, "127.0.0.1:80"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sent.Bytes()[:3], []byte{5, 1, 0}) {
		t.Fatalf("wrong no-auth negotiation: %v", sent.Bytes())
	}
	if err := (outboundProxyConfig{username: "u", password: "p"}).negotiateSOCKS(
		socksTranscript{bytes.NewReader([]byte{5, 2, 1, 1}), io.Discard}, "repo.invalid:443"); err == nil {
		t.Fatal("SOCKS5 authentication rejection was accepted")
	}
}

func TestSOCKS5CancellationAndProxyURLValidation(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := l.Accept()
		if err == nil {
			defer conn.Close()
			_, _ = io.Copy(io.Discard, conn)
		}
	}()
	defer func() {
		_ = l.Close()
		<-done
	}()
	timer := time.AfterFunc(50*time.Millisecond, cancel)
	defer timer.Stop()
	_, err = (outboundProxyConfig{}).socksDialer(l.Addr().String())(ctx, "tcp", "repo.invalid:443")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled negotiation returned %v", err)
	}

	for _, proxy := range []string{"http://user:secret@localhost:3128", "file:///tmp/socket", "http://localhost:65536", "https://localhost/?key=secret"} {
		_, err := (outboundProxyConfig{url: proxy}).parse()
		if !domain.IsCode(err, domain.ErrCodeInvalidInput) || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid or unsanitized proxy validation result: %v", err)
		}
	}
}
