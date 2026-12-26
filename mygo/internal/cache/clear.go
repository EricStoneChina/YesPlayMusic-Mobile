package cache

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Size is the bytes of the files under path.
func Size(path string) int64 {
	var n int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// Clear stops the downloads and removes only files in the cache layout.
func (a *Audio) Clear() error {
	a.mu.Lock()
	a.gen++
	a.drop(func(string) bool { return true })
	waits := make([]chan struct{}, 0, len(a.inflight))
	for _, d := range a.inflight {
		d.cancel()
		waits = append(waits, d.done)
	}
	a.mu.Unlock()
	for _, w := range waits {
		<-w
	}
	dir := a.dir()
	songs, orphans, result := a.entries(dir)
	remove := func(path string) error {
		err := RemoveFile(dir, path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for audio, files := range songs {
		// Keep the description if the song is locked, so a retry still
		// knows what to remove.
		if err := remove(audio); err != nil {
			result = clearResult(result, err)
			continue
		}
		for _, f := range files {
			if f.path != audio {
				result = clearResult(result, remove(f.path))
			}
		}
	}
	for _, f := range orphans {
		result = clearResult(result, remove(f.path))
	}
	return result
}

// Size is the bytes of the pictures kept: from the web, and made small.
func (t *Thumbs) Size() int64 {
	var n int64
	for _, dir := range []string{t.thumbDir(), t.imageDir()} {
		_ = visitPictures(dir, func(_ string, st os.FileInfo) error {
			n += st.Size()
			return nil
		})
	}
	return n
}

// Clear deletes the pictures kept.
func (t *Thumbs) Clear() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	clearDir := func(dir string) error {
		return visitPictures(dir, func(path string, _ os.FileInfo) error {
			return RemoveFile(dir, path)
		})
	}
	return clearResult(clearDir(t.dir), clearDir(t.images))
}

// clearResult preserves the distinction between skipping unknown files
// and failing to remove an actual cache entry.
func clearResult(result, err error) error {
	if err != nil && (result == nil || result == ErrUnrecognized) {
		return err
	}
	return result
}
