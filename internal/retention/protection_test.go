package retention

import (
	"slices"
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestExplainFileConditions(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -30), now.AddDate(0, 0, -1)
	pol := domain.RetentionPolicy{
		PathPrefix: "dist/", MaxAgeDays: 14, ExcludeRegex: "^dist/pinned/",
		Rules: []domain.RetentionRule{{PathPrefix: "ci/", IdleDays: 7}, {PathPrefix: "dist/", MinSizeBytes: 100}},
	}
	s, err := compileRetentionRules(pol, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		updated    time.Time
		downloaded *time.Time
		size       int64
		reason     string
		matched    []int
	}{
		{"other/x", old, nil, 200, "outside", nil},
		{"dist/pinned/a", old, nil, 125, "excluded", []int{1, 3}},
		{"dist/new", recent, nil, 1, "age", nil},
		{"dist/large", recent, nil, 125, "candidate", []int{3}},
		{"ci/no-history", old, nil, 1, "unknownDownload", nil},
		{"ci/updated", recent, &old, 1, "recent", nil},
		{"ci/used", old, &recent, 1, "recent", nil},
		{"ci/idle", old, &old, 1, "candidate", []int{2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := domain.Asset{Path: tc.name, UpdatedAt: tc.updated, LastDownloadedAt: tc.downloaded, SizeBytes: tc.size}
			var detail Explanation
			got := s.fileSequence(pol)(a, "", &detail)
			if got != tc.reason || !slices.Equal(detail.Groups, tc.matched) || len(detail.Conditions) != 3 {
				t.Fatalf("%s: %+v", got, detail)
			}
			candidates, _ := s.candidates([]domain.Asset{a}, pol, nil, nil)
			if (len(candidates) == 1) != (got == "candidate") {
				t.Fatal("explanation diverged from preview")
			}
		})
	}
}

func TestFileProtectionDoesNotShiftKeepFloor(t *testing.T) {
	pol := domain.RetentionPolicy{KeepLastVersions: 1, RetentionProtection: domain.RetentionProtection{ProtectedPrefix: "lts/"}}
	s, err := compileRetentionRules(pol, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	next := s.fileSequence(pol)
	for _, tc := range []struct{ path, build, want string }{
		{"newest", "", "latest"}, {"lts/one", "promoted", "release"}, {"lts-other/two", "", "candidate"}, {"ci/three", "build", "build"},
	} {
		if got := next(domain.Asset{Path: tc.path}, tc.build, nil); got != tc.want {
			t.Fatalf("%s = %s", tc.path, got)
		}
	}
}
