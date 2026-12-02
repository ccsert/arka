package cli_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/pkg/api"
)

func TestExchangeOIDCCommand(t *testing.T) {
	setupConfig(t, "")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/oidc/exchange" || r.Header.Get("Authorization") != "" {
			t.Error("exchange must call the public endpoint without forwarding profile credentials")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var in api.ExchangeWorkloadOIDCTokenRequest
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.JWT != "jwt.from.stdin" || in.Provider != "ci" ||
			in.TTLSeconds == nil || *in.TTLSeconds != 60 || len(in.Scopes) != 1 || in.Scopes[0] != "write" {
			t.Error("unexpected exchange request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"token":"arkat_issued","tokenType":"Bearer","scopes":["write"]}`)
	}))
	defer server.Close()
	for _, jsonOutput := range []bool{false, true} {
		cmd := cli.NewRootCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetIn(strings.NewReader("jwt.from.stdin\n"))
		args := []string{"--url", server.URL, "--token", "test", "auth", "exchange-oidc", "--provider", "ci", "--scope", "write", "--ttl-seconds", "60"}
		if jsonOutput {
			args = append(args, "--json")
		}
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if jsonOutput {
			var result api.ExchangeWorkloadOIDCTokenResponse
			if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Token != "arkat_issued" || result.TokenType != "Bearer" {
				t.Fatal("JSON output omitted the issued credential")
			}
		} else if out.String() != "arkat_issued\n" {
			t.Fatal("default output must contain only the token")
		}
	}
}
