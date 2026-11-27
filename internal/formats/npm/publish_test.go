package npm

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestPublishSpoolEscapesAndFieldOrder(t *testing.T) {
	for _, json := range []string{
		`{"versions":{},"_attachments":{"a":{"length":2,"data":"\/\u002fr\u003d","content_type":"custom"},"b":{"data":"eA=="}}}`,
		`{"_attachments":{"b":{"data":"eA=="},"a":{"content_type":"custom","data":"//\r\nr=","length":2}},"versions":{}}`,
	} {
		var p publishPayload
		doc, files, err := p.parse(strings.NewReader(json))
		if err != nil {
			t.Fatal(err)
		}
		if len(doc) != 1 || string(doc["versions"]) != "{}" || len(files) != 2 {
			t.Fatal(doc, files)
		}
		for name, want := range map[string][]byte{"a": {0xff, 0xfa}, "b": {'x'}} {
			a := files[name]
			data, err := io.ReadAll(io.NewSectionReader(p.file, a.offset, a.size))
			if err != nil || !bytes.Equal(data, want) {
				t.Fatal(name, data, err)
			}
		}
		p.close()
	}
	for _, bad := range []string{`{"_attachments":{"a":{"data":"eA==eA=="}}}`, `{"_attachments":{"a":{"data":"X","length":3}}}`, `{"versions":{"x": }}`, `{}{}`, `{"_attachments":{"a":{"data":"\\!"}}}`, `{"_attachments":{"a":{"data":"eA==","length":3}}}`} {
		var p publishPayload
		_, _, err := p.parse(strings.NewReader(bad))
		p.close()
		if err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
