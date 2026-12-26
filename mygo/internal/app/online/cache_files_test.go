package online

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qier222/YesPlayMusic/mygo/internal/cache"
)

func TestRequestsOnlyRemoveVerifiedAnswers(t *testing.T) {
	root, err := cache.CustomDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "requests")
	d := &Data{Dir: dir, MaxBytes: 1}
	key := "fixture/kept"
	file := d.file(key)
	other := d.file("fixture/other")
	tmp := file + ".tmp"
	unknown := map[string][]byte{
		tmp:                              []byte("original"),
		filepath.Join(dir, "notes.json"): []byte{0, 255, 13, 10},
		filepath.Join(filepath.Dir(file), "nested", filepath.Base(file)):   []byte("nested"),
		filepath.Join(filepath.Dir(file), strings.Repeat("c", 24)+".json"): []byte(`{"key":"fixture/kept","at":"2026-01-01T00:00:00Z","data":1}`),
		other: []byte(`{"private":true}`),
	}
	for path, b := range unknown {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-200 * 24 * time.Hour)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	keep(t, d, "fixture/other")
	keep(t, d, key)
	st, err := os.Stat(file)
	if err != nil || d.Size() != st.Size() {
		t.Fatal("size included unverified files")
	}
	d.Trim()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("trim did not reclaim answer")
	}
	d.Invalidate("")
	keep(t, d, key)
	d.Invalidate("fixture/")
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("invalidation did not remove answer")
	}
	keep(t, d, key)
	if err := d.Clear(); err != cache.ErrUnrecognized || d.Size() != 0 {
		t.Fatalf("clear left cache entries or failed to report unknown files: %v", err)
	}
	for path, want := range unknown {
		if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
			t.Errorf("unverified file changed: %s", filepath.Base(path))
		}
	}
}
