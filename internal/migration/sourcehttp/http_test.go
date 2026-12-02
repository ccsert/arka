package sourcehttp

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type unboundedWhitespace struct {
	bytesRead int64
}

func (r *unboundedWhitespace) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	r.bytesRead += int64(len(p))
	return len(p), nil
}

func TestRejectOversizeJSON(t *testing.T) {
	for _, tc := range []struct {
		name          string
		contentLength int64
		bytesRead     int64
	}{
		{"advertised", maxJSONResponseBytes + 1, 0},
		{"streamed", -1, maxJSONResponseBytes + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &unboundedWhitespace{}
			resp := &http.Response{StatusCode: http.StatusOK, ContentLength: tc.contentLength, Body: io.NopCloser(body)}
			out := struct{}{}
			err := Decode(resp, "fixture token", &out)
			if err == nil || !strings.Contains(err.Error(), "JSON response exceeds") || body.bytesRead != tc.bytesRead {
				t.Fatalf("oversize response: %v, bytes read %d", err, body.bytesRead)
			}
		})
	}
}

type testRoundTripper func(*http.Request) (*http.Response, error)

func (f testRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCrossOriginRedirectRequiresPublicHTTPSDial(t *testing.T) {
	for _, endpoint := range []string{
		"http://public.example/blob",
		"https://127.0.0.1/blob",
		"https://localhost/blob",
		"https://[::ffff:127.0.0.1]/blob",
		"https://169.254.169.254/blob",
		"https://168.63.129.16/blob",
		"https://10.0.0.1/blob",
		"https://172.16.0.1/blob",
		"https://192.168.0.1/blob",
		"https://[fc00::1]/blob",
		"https://[fe80::1]/blob",
	} {
		t.Run(endpoint, func(t *testing.T) {
			assertRedirectRejected(t, "https://source.example/artifact", endpoint)
		})
	}
}

func TestLoopbackSourceRedirectRequiresPublicNonLoopbackDial(t *testing.T) {
	for _, endpoint := range []string{
		"https://10.0.0.1/blob",
		"https://169.254.169.254/blob",
		"https://[fe80::1]/blob",
		"https://168.63.129.16/blob",
	} {
		t.Run(endpoint, func(t *testing.T) {
			assertRedirectRejected(t, "http://127.0.0.1/artifact", endpoint)
		})
	}
}

func assertRedirectRejected(t *testing.T, source, endpoint string) {
	t.Helper()
	client := Client(true)
	transport := client.Transport.(*assetTransport)
	transport.direct = testRoundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != source {
			t.Errorf("used the unrestricted transport for %s", r.URL.Host)
			return nil, errors.New("unexpected request")
		}
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect, Body: http.NoBody,
			Header: http.Header{"Location": {endpoint}},
		}, nil
	})
	req, err := Request(t.Context(), source, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := Do(client, req, "test download")
	if resp != nil || err == nil || !strings.Contains(err.Error(), errUnsafeRedirect.Error()) {
		t.Fatalf("unsafe redirect produced response %v, error %v", resp, err)
	}
}

func TestAssetReadStallCancelsRequest(t *testing.T) {
	closed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(closed)
	}))
	defer server.Close()

	client := Client(true)
	transport := client.Transport.(*assetTransport)
	if transport.direct.(*http.Transport).ResponseHeaderTimeout <= 0 || transport.public.(*http.Transport).ResponseHeaderTimeout <= 0 {
		t.Fatal("asset transports lack a response header timeout")
	}
	transport.timeout = 75 * time.Millisecond
	req, err := Request(t.Context(), server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := Do(client, req, "test download")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if string(data) != "first" || !errors.Is(err, errAssetReadStalled) {
		t.Fatalf("stalled read returned %q, %v", data, err)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("body timeout did not cancel the upstream request")
	}
}
