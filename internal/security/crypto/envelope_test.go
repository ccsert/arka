package crypto

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEnvelopeRotationAndAuthentication(t *testing.T) {
	oldKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	newKey := strings.Repeat("ab", 32)
	old, err := New("old", oldKey, "")
	if err != nil {
		t.Fatal(err)
	}
	rotated, err := New("new", newKey, `{"old":"`+oldKey+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	wrong, _ := New("old", newKey, "")
	val := "fixture-sensitive"
	scope := "table.column/row"
	cipher := old.Seal(scope, val)
	if cipher == old.Seal(scope, val) || strings.Contains(cipher, val) {
		t.Fatal("expected randomized envelope")
	}
	plain, kid, err := rotated.Open(scope, cipher)
	if plain != val || kid != "old" || err != nil {
		t.Fatal(kid, err)
	}
	second := rotated.Seal(scope, plain)
	latest, _ := New("new", newKey, "")
	if v, _, err := latest.Open(scope, second); v != val || err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		r            *Keyring
		scope, value string
	}{{old, "another row", cipher}, {latest, scope, cipher}, {wrong, scope, cipher}, {old, scope, "enc:v1:old:!"}, {old, scope, "enc:v2:old:invalid"}} {
		p, _, err := tc.r.Open(tc.scope, tc.value)
		if err == nil || p != "" || strings.Contains(err.Error(), val) {
			t.Fatal("invalid envelope accepted or leaked")
		}
	}
	if v, id, err := old.Open(scope, val); v != val || id != "" || err != nil {
		t.Fatal("legacy credentials unreadable")
	}
	for _, key := range []string{"", "insecure", strings.Repeat("ab", 16)} {
		if _, err := New("test", key, ""); err == nil {
			t.Fatal("accepted invalid key length")
		}
	}
}
func TestDevelopmentKeyConcurrentFirstStart(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	var keys [12]string
	for i := range keys {
		wg.Go(func() {
			v, err := DevelopmentKey(dir)
			if err != nil {
				t.Error(err)
			}
			keys[i] = v
		})
	}
	wg.Wait()
	for _, key := range keys {
		if key != keys[0] || key == "" {
			t.Fatal("development key changed")
		}
	}
	info, err := os.Stat(filepath.Join(dir, "credential.key"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(err)
	}
}
