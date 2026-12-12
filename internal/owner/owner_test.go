package owner

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerLifecycle(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir)
	if s.Exists() {
		t.Fatal("no owner yet")
	}
	if _, err := s.Create("vys", "hash", "rk"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Create("other", "h", "r"); err != ErrExists {
		t.Fatalf("second owner: %v", err)
	}
	o, err := s.Update(func(o *Owner) { o.PasswordHash = "new" }, true)
	if err != nil || o.SessionVersion != 2 || o.PasswordHash != "new" {
		t.Fatalf("%+v %v", o, err)
	}
	info, _ := os.Stat(filepath.Join(dir, "owner.json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
	key, _ := SessionKey(dir, func(b []byte) error { _, err := rand.Read(b); return err })
	again, _ := SessionKey(dir, nil)
	if len(key) != 32 || string(key) != string(again) {
		t.Fatal("session key not persisted")
	}
}
