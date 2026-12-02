package domain

import (
	"reflect"
	"strings"
	"testing"
)

func TestPropertyValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []PropertyEntry
		valid   bool
	}{
		{"empty value", []PropertyEntry{{"qa.status", ""}}, true},
		{"maximum lengths", []PropertyEntry{{strings.Repeat("k", 128), strings.Repeat("🧪", 1024)}}, true},
		{"oversized value", []PropertyEntry{{"qa.status", strings.Repeat("測", 1025)}}, false},
		{"oversized key", []PropertyEntry{{strings.Repeat("k", 129), "v"}}, false},
		{"invalid key", []PropertyEntry{{"qa/status", "v"}}, false},
		{"duplicate keys", []PropertyEntry{{"qa.status", "v"}, {"qa.status", "w"}}, false},
		{"embedded NUL", []PropertyEntry{{"qa.status", "v\x00w"}}, false},
		{"too many properties", make([]PropertyEntry, MaxProperties+1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateProperties(tc.entries); (err == nil) != tc.valid {
				t.Fatalf("validation error: %v", err)
			}
		})
	}
}

func TestParsePropertyFilters(t *testing.T) {
	got, err := ParsePropertyFilters([]string{"z=a=b,c", "a="})
	want := []PropertyEntry{{"a", ""}, {"z", "a=b,c"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("filters = %+v, %v", got, err)
	}
	if _, err := ParsePropertyFilters([]string{"missing-separator"}); !IsCode(err, ErrCodeInvalidInput) {
		t.Fatalf("invalid filter error = %v", err)
	}
}
