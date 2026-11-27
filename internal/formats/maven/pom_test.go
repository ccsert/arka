package maven

import (
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestInspectPOM(t *testing.T) {
	name := "com/example/widget/1.2.3/widget-1.2.3.pom"
	const doc = `<project xmlns="http://maven.apache.org/POM/4.0.0">
		<name>Widget</name><description> Some &amp; more </description><url>https://example.test/widget</url>
		<licenses><license><name>Apache 2.0</name></license><license><name>MIT</name></license></licenses>
	</project>`
	_, coord, err := New().ParsePath(name)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := inspectPOM(name, strings.NewReader(doc), coord)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(replayed)
	if err != nil || string(data) != doc {
		t.Fatalf("POM changed: %v", err)
	}
	var got struct {
		GroupID, Name, Description, URL string
		Licenses                        []string
	}
	if err := json.Unmarshal(coord.Attributes, &got); err != nil || got.GroupID != "com.example" ||
		got.Name != "Widget" || got.Description != "Some & more" || got.URL != "https://example.test/widget" ||
		!reflect.DeepEqual(got.Licenses, []string{"Apache 2.0", "MIT"}) {
		t.Fatalf("attributes = %s, err = %v", coord.Attributes, err)
	}
	for _, invalid := range []string{"<invalid", strings.Repeat("x", pomMetadataLimit+100)} {
		original := string(coord.Attributes)
		replayed, err := inspectPOM(name, strings.NewReader(invalid), coord)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(replayed)
		if err != nil || string(data) != invalid || string(coord.Attributes) != original {
			t.Fatal("unrecognized POM must retain the payload and original attributes")
		}
	}
}
