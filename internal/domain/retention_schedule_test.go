package domain

import "testing"

func TestCombinedRetentionLimits(t *testing.T) {
	limits := RetentionSchedule{Zone: "UTC", Hour: 0, MaxFiles: 10, MaxBytes: 50, MaxPercent: 20}
	if _, err := limits.Location(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		files, size, total int64
		want               string
	}{
		{10, 50, 50, ""}, {11, 50, 100, "files"}, {10, 51, 50, "bytes"}, {10, 50, 49, "percent"},
		{1, 1, 4, "percent"}, {0, 0, 0, ""}, {1, 1, 0, "percent"},
	} {
		if got := limits.Excess(RetentionRunResult{DeletedAssets: tc.files, ReclaimedBytes: tc.size, RepositoryFiles: tc.total}); got != tc.want {
			t.Errorf("%+v: %s", tc, got)
		}
	}
}
