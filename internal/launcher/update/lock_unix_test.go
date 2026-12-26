//go:build linux || darwin

package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerAndUpdateCannotOverlap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wfeature-server")
	if err := os.WriteFile(path, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	first, err := lock(path, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := lock(path, false)
	if err != nil {
		t.Fatalf("independent servers must be allowed: %v", err)
	}
	first.Close()
	if f, err := lock(path, true); err == nil {
		f.Close()
		t.Fatal("updater accepted a running server")
	}
	second.Close()
	held, err := lock(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	for _, update := range []bool{false, true} {
		if f, err := lock(path, update); err == nil {
			f.Close()
			t.Errorf("server or second updater during update (update=%v)", update)
		}
	}
}
