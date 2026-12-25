package drone

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Concurrent SetMeta calls on different keys all land: each read-modify-write holds the meta lock.
func TestSetMetaConcurrentKeysAllLand(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meta.json")
	os.WriteFile(p, []byte(`{"name": "a"}`), 0o644)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			if err := SetMeta(p, fmt.Sprintf("k%d", i), "v"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	m, err := LoadMeta(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 40 {
		if _, ok := m.v.Get(fmt.Sprintf("k%d", i)); !ok {
			t.Errorf("k%d lost", i)
		}
	}
}
