package cache

import (
	"path/filepath"
	"testing"
)

func TestCachesMeasureAndClear(t *testing.T) {
	dir := t.TempDir()
	th, co, au := NewThumbs(dir), NewColors(dir), NewAudio(dir)
	for _, f := range []string{"thumbs/0123456789abcdef0123456789abcdef-48.jpg", "images/0123456789abcdef0123456789abcdef"} {
		p := filepath.Join(dir, f)
		put(t, p, 100, 0)
	}
	if err := co.Save(map[string]uint32{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if n, _ := au.Adopt(t.Context(), foundSongs(t, 1)); n != 1 {
		t.Fatal("song not cached")
	}
	if th.Size() != 200 || co.Size() == 0 || au.Size() <= 1000 || th.Size()+co.Size()+au.Size() != Size(dir) {
		t.Fatalf("sizes %d %d %d", th.Size(), co.Size(), au.Size())
	}
	if th.Clear() != nil || co.Clear() != nil || au.Clear() != nil {
		t.Fatal("clear failed")
	}
	if Size(dir) != 0 || co.Clear() != nil {
		t.Fatalf("%d bytes left, or clearing nothing fails", Size(dir))
	}
}
