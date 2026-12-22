package e2e

import (
	"bytes"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/ccsert/arka/internal/cli"
	"github.com/ccsert/arka/internal/htmlview"
	"github.com/ccsert/arka/pkg/api"
	"github.com/ccsert/arka/pkg/client"
)

func TestLiveHTMLIndex(t *testing.T) {
	f := newOperationsFixture(t)
	repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: "html-private", Format: "raw", Type: "hosted"})
	mustOperations(t, err)
	raw := `<h1>CI &amp; Test</h1><table><tr><td class="ok">Passed</td></tr></table><script>ignored()</script>`
	prefix := "build #1/中文 100%/"
	file := "index + #.HTML"
	for _, name := range []string{file, "<test>.txt", "z.txt"} {
		u := url.URL{Path: prefix + name}
		if got := f.put(t, repo.Name, u.EscapedPath(), []byte(raw), "text/html"); got != 201 {
			t.Fatalf("upload %s: %d", name, got)
		}
	}
	get := func(method, route, token string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(f.ctx, method, f.auth.BaseURL+route, nil)
		mustOperations(t, err)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := f.auth.HTTPClient.Do(req)
		mustOperations(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		mustOperations(t, err)
		if resp.StatusCode != status {
			t.Fatalf("%s %s: %d, want %d: %.150s", method, route, resp.StatusCode, status, body)
		}
		if status == 200 && (resp.Header.Get("Cache-Control") != "private, no-store" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html")) {
			t.Fatalf("index headers: %v", resp.Header)
		}
		if status == 401 && resp.Header.Get("WWW-Authenticate") == "" {
			t.Fatal("missing challenge")
		}
		return string(body)
	}
	root := "/browse/" + repo.Name + "/"
	token := f.auth.Token
	get("GET", root, "", 401)
	get("GET", root, "invalid", 401)
	get("PUT", root, token, 405)
	get("GET", root+"?limit=101", token, 400)
	get("GET", root+"?cursor=invalid", token, 400)
	get("GET", root+"%2e%2e/", token, 400)
	get("GET", root+"?report=dir%2Ftest.html", token, 400)
	index := get("GET", root, token, 200)
	if !strings.Contains(index, root+"build%20%231/") || strings.Contains(index, token) {
		t.Fatal(index)
	}
	dir := (&url.URL{Path: root + prefix}).EscapedPath()
	next := regexp.MustCompile(`rel="next" href="([^"]+)"`)
	page := dir + "?limit=1"
	for _, name := range []string{"<test>.txt", file, "z.txt"} {
		text := get("GET", page, token, 200)
		if !strings.Contains(html.UnescapeString(text), "<bdi>"+name+"</bdi>") || strings.Contains(text, "<test>") {
			t.Fatal(text)
		}
		if name == file && !strings.Contains(html.UnescapeString(text), (&url.URL{Path: "/repository/" + repo.Name + "/" + prefix + file}).EscapedPath()) {
			t.Fatal(text)
		}
		m := next.FindStringSubmatch(text)
		if name == "z.txt" {
			if len(m) > 0 {
				t.Fatal("unexpected next page")
			}
			break
		}
		if len(m) != 2 {
			t.Fatal("missing next page")
		}
		page = html.UnescapeString(m[1])
	}
	reportURL := dir + "?report=" + url.QueryEscape(file)
	get("GET", reportURL, "", 401)
	if b := get("HEAD", reportURL, token, 200); b != "" {
		t.Fatal("unexpected body")
	}
	view := get("GET", reportURL, token, 200)
	if strings.Contains(view, "ignored()") || !strings.Contains(view, "<td>Passed</td>") {
		t.Fatal(view)
	}
	result, err := f.auth.GetRepositoryHTMLReport(f.ctx, repo.ID, &client.GetRepositoryHTMLReportParams{Path: prefix + file})
	mustOperations(t, err)
	if !strings.Contains(view, "<article>"+result.Fragment+"</article>") || result.SHA256 == "" {
		t.Fatal("inconsistent HTML views")
	}
	anon := client.New(f.auth.BaseURL, "")
	_, err = anon.GetRepositoryHTMLReport(f.ctx, repo.ID, &client.GetRepositoryHTMLReportParams{Path: prefix + file})
	expectArkaStatus(t, err, 401)
	cmd := cli.NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"--url", f.auth.BaseURL, "--token", token, "asset", "html-report", repo.ID, "--path", prefix + file, "--json"})
	mustOperations(t, cmd.ExecuteContext(f.ctx))
	var got api.HTMLReport
	mustOperations(t, json.Unmarshal(out.Bytes(), &got))
	if got != result {
		t.Fatal("CLI report differs")
	}
	if f.put(t, repo.Name, "large.htm", bytes.Repeat([]byte("x"), htmlview.MaxBytes+1), "text/html") != 201 {
		t.Fatal("large upload")
	}
	get("GET", root+"?report=large.htm", token, 400)
	get("GET", "/repository/"+repo.Name+"/", token, 400)
}

func TestLiveHTMLIndexGroup(t *testing.T) {
	f := newOperationsFixture(t)
	create := func(name string, public bool, ids ...string) api.Repository {
		t.Helper()
		kind := "hosted"
		if len(ids) > 0 {
			kind = "group"
		}
		repo, err := f.auth.CreateRepository(f.ctx, api.CreateRepositoryRequest{Name: name, Type: kind, Format: "raw", AnonymousRead: public, MemberIDs: ids})
		mustOperations(t, err)
		return repo
	}
	first := create("visible-first", true)
	last := create("visible-last", true)
	private := create("private-leaf", false)
	hidden := create("inaccessible-ancestor", false, last.ID)
	nested := create("readable-group", true, first.ID, private.ID)
	root := create("html-root", true, hidden.ID, nested.ID, first.ID, last.ID)
	anon := client.New(f.auth.BaseURL, "")
	for _, tc := range []struct {
		c        *client.Client
		expected []api.Repository
	}{
		{anon, []api.Repository{first, last}},
		{f.auth, []api.Repository{last, first, private}},
	} {
		tree, err := tc.c.BrowseRepositoryTree(f.ctx, root.ID, &client.BrowseRepositoryTreeParams{IncludeMembers: new(true)})
		mustOperations(t, err)
		if len(tree.Members) != len(tc.expected) {
			t.Fatalf("unexpected members: %+v", tree.Members)
		}
		for i, want := range tc.expected {
			if tree.Members[i].ID != want.ID || tree.Members[i].Name != want.Name {
				t.Fatal(tree.Members)
			}
		}
	}
	resp, err := anon.HTTPClient.Get(anon.BaseURL + "/browse/" + root.Name + "/docs/")
	mustOperations(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	mustOperations(t, err)
	text := string(body)
	if resp.StatusCode != 200 || strings.Contains(text, private.Name) || strings.Contains(text, hidden.Name) || strings.Count(text, "/browse/"+first.Name+"/docs/") != 1 || !strings.Contains(text, "/browse/"+last.Name+"/docs/") {
		t.Fatalf("invalid group index: %d %.350s", resp.StatusCode, text)
	}
}
