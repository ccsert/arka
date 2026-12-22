package htmlview

import (
	"strings"
	"testing"
)

func TestStaticReport(t *testing.T) {
	tests := []struct{ raw, want string }{
		{`<head><title>Build</title><style>p {color:red}</style></head><h1 id="title">Build &amp; test</h1><table><tr><td onclick="run()">5</td></tr></table>`, `<h1>Build &amp; test</h1><table><tr><td>5</td></tr></table>`},
		{`<div id="app"></div><script>start()</script>`, ""},
		{`<meta http-equiv="refresh"><form><a href="elsewhere">read</a><input></form><img src="elsewhere"><script>ignored()</script><svg><text>omit</text></svg>`, "read"},
		{`<div><code>&lt;img&gt; &amp; ok</code>`, `<div><code>&lt;img&gt; &amp; ok</code></div>`},
		{`<pre><b>line</pre><iframe>hidden</iframe>`, `<pre><b>line</b></pre>`},
	}
	for _, tc := range tests {
		got, err := render(tc.raw)
		if err != nil || string(got) != tc.want {
			t.Errorf("%q -> %q %v", tc.raw, got, err)
		}
	}
	for _, raw := range []string{"\xff", "\x00", strings.Repeat("<div>", 129)} {
		if _, err := render(raw); err == nil {
			t.Error("accepted invalid or deeply nested report")
		}
	}
}
