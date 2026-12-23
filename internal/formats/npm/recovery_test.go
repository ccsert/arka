package npm

import (
	"encoding/json"
	"testing"

	"github.com/ccsert/arka/internal/domain"
)

func TestRecoveryViewFiltersLocalArchivesWithoutRewritingImports(t *testing.T) {
	const pkg = "@team/demo"
	const body = `{
 "name":"@team/demo","description":"package info",
 "dist-tags":{"latest":"2","old":"1"},
 "time":{"created":"then","1":"a","2":"b"},
 "versions":{
  "1":{"dist":{"tarball":"https://registry.example/base/repository/local/@team/demo/-/demo-1.tgz","integrity":"abc"}},
  "2":{"dist":{"tarball":"/repository/local/@team/demo/-/demo-2.tgz","shasum":"abc"}},
  "3":{"dist":{"tarball":"https://upstream.example/@team/demo/-/demo-3.tgz","shasum":"abc"}},
  "4":{"description":"metadata-only"}
 }}`
	repo := domain.Repository{Name: "local", Type: domain.RepoTypeHosted}
	for _, full := range []bool{true, false} {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		filtered, err := filterPackument(pkg, doc, map[string]bool{pkg + "/-/demo-2.tgz": true}, full, repo)
		if err != nil {
			t.Fatal(err)
		}
		versions, err := readPackumentMap[json.RawMessage](filtered["versions"])
		if err != nil {
			t.Fatal(err)
		}
		if versions["1"] != nil || versions["2"] == nil || (versions["3"] != nil) != full || (versions["4"] != nil) != full || string(filtered["dist-tags"]) != `{"latest":"2"}` {
			t.Fatal(string(filtered["versions"]), string(filtered["dist-tags"]))
		}
		if full && (string(filtered["description"]) != `"package info"` || string(filtered["time"]) != `{"2":"b","created":"then"}`) {
			t.Fatal(string(filtered["time"]))
		}
		if !full && (filtered["description"] != nil || filtered["time"] != nil) {
			t.Fatal("scoped reader received hidden metadata")
		}
	}
}
