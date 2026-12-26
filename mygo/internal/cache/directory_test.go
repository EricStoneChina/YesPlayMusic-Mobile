package cache

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, path string, data []byte) func() {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, data) {
			t.Errorf("%s changed: %v", filepath.Base(path), err)
		}
	}
}

func TestCustomCacheRequiresItsOwnMarker(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, customName)
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := CustomDir(parent); err == nil || exists(filepath.Join(root, marker)) {
		t.Fatal("claimed an unmarked folder")
	}
	check := fixture(t, filepath.Join(root, marker), []byte("unrelated marker"))
	if _, err := CustomDir(parent); err == nil {
		t.Fatal("reused a folder with the wrong marker")
	}
	check()

	parent = t.TempDir()
	root, err := CustomDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	if reopened, err := CustomDir(parent); err != nil || reopened != root {
		t.Fatal("could not reopen marked cache")
	}
	a, th, c := NewAudio(root), NewThumbs(root), NewColors(root)
	if n, _ := a.Adopt(t.Context(), foundSongs(t, 1)); n != 1 {
		t.Fatal("not adopted")
	}
	if err := c.Save(map[string]uint32{"old": 42}); err != nil {
		t.Fatal(err)
	}
	checkImage := fixture(t, filepath.Join(root, "images", strings.Repeat("a", 32)), []byte("old"))
	before := Size(root)
	evictions := append(a.evictable(), th.evictable()...)
	if len(evictions) != 2 {
		t.Fatalf("got %d eviction candidates", len(evictions))
	}
	checkMarker := fixture(t, filepath.Join(root, marker), bytes.Repeat([]byte{'?'}, len(signature)))
	for _, k := range evictions {
		if k.remove() {
			t.Fatal("stale trim candidate ignored marker loss")
		}
	}
	NewSpace(a, th, 1).Trim()
	if th.Clear() == nil || a.Clear() == nil || c.Clear() == nil || c.Save(map[string]uint32{"new": 24}) == nil {
		t.Fatal("cache changed without proof of ownership")
	}
	if Size(root) != before {
		t.Error("changed bytes in an unverified root")
	}
	checkImage()
	checkMarker()
}

func TestOnlyCacheEntriesAreClearedOrTrimmed(t *testing.T) {
	root, err := CustomDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, th, c := NewAudio(root), NewThumbs(root), NewColors(root)
	s := NewSpace(a, th, 0)
	if n, _ := a.Adopt(t.Context(), foundSongs(t, 1)); n != 1 {
		t.Fatal("not adopted")
	}
	validPic := put(t, filepath.Join(root, "thumbs", strings.Repeat("0", 32)+"-48.jpg"), 44, 48*time.Hour)
	for _, name := range []string{
		"images/holiday.png", "images/nested/" + strings.Repeat("a", 32), "images/.tmp",
		"thumbs/" + strings.Repeat("a", 32), "thumbs/notes.tmp",
		"audio/12345678/personal.mp3", "audio/12345678/sub/old.txt",
		"audio/12345678/" + strings.Repeat("0", 24) + ".txt",
		"audio/elsewhere/" + strings.Repeat("0", 24) + ".flac", "cover_colors.json", "cover_colors.json.tmp",
	} {
		defer fixture(t, filepath.Join(root, name), []byte{0x80, 0, 0xff, 1})()
	}
	if c.Size() != 0 || c.Save(map[string]uint32{"fixture": 1}) != ErrUnrecognized {
		t.Fatal("claimed another color file")
	}
	if th.Size() != 44 || a.Size() <= 1000 {
		t.Fatal("wrong size")
	}
	s.limit.Store(1)
	s.Trim()
	if exists(validPic) || a.Size() != 0 {
		t.Fatal("real entries were not trimmed")
	}
	if th.Clear() != ErrUnrecognized || a.Clear() != ErrUnrecognized || c.Clear() != ErrUnrecognized {
		t.Fatal("missing preservation notice")
	}
}

func TestAudioMetadataCannotNameAnotherFile(t *testing.T) {
	root, err := CustomDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewAudio(root)
	key := "fixture/unsafe"
	mp := a.metaPath(key)
	victim := filepath.Join(root, "private.txt")
	check := fixture(t, victim, []byte("unrelated"))
	rel, err := filepath.Rel(filepath.Dir(mp), victim)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(audioMeta{Key: key, File: rel, Version: audioVersion, Saved: time.Now().Add(-90 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	checkMeta := fixture(t, mp, b)
	if a.Has(key) {
		t.Error("accepted invalid metadata")
	}
	a.Trim()
	for _, k := range a.evictable() {
		k.remove()
	}
	a.Invalidate("")
	if a.Clear() != ErrUnrecognized {
		t.Fatal("no preservation notice")
	}
	checkMeta()
	check()
}

func TestCustomCacheRejectsLinkedCategory(t *testing.T) {
	parent := t.TempDir()
	root, err := CustomDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	check := fixture(t, filepath.Join(other, strings.Repeat("a", 32)), []byte("must survive"))
	if err := os.Symlink(other, filepath.Join(root, "images")); err != nil {
		t.Skip("symlinks unavailable")
	}
	if _, err := CustomDir(parent); err == nil {
		t.Fatal("accepted a linked category")
	}
	th := NewThumbs(root)
	NewSpace(NewAudio(root), th, 1).Trim()
	if th.Clear() == nil {
		t.Fatal("linked category did not fail closed")
	}
	check()
}

func TestAudioAdoptionLeavesUnknownDestinations(t *testing.T) {
	root, err := CustomDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := NewAudio(root)
	for i, song := range foundSongs(t, 4) {
		mp := a.metaPath(song.Key)
		media := filepath.Join(filepath.Dir(mp), hashed(song.Key)+".mp3")
		file := []string{mp, media, mp + ".tmp", media + ".tmp"}[i]
		check := fixture(t, file, []byte("private data"))
		if came, _ := a.adopt(t.Context(), song); came {
			t.Fatal("overwrote an existing file")
		}
		check()
	}
}
