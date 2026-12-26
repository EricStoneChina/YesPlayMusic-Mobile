package cache

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Only a newly created directory may be claimed. An existing directory of
// the same name, even an empty one, needs the marker from an earlier run.
const (
	customName = "YesPlayMusic.cache"
	marker     = ".yesplaymusic"
	signature  = "YesPlayMusic/mygo cache v1\n"
)

var (
	ErrUnrecognized = errors.New("cache: unrecognized files left in place")
	errUnsafe       = errors.New("cache: unsafe or unverified directory")
	bucket          = regexp.MustCompile("^[0-9a-f]{8}$")
)

// CustomDir opens the app's subdirectory, never the selected folder itself.
func CustomDir(parent string) (string, error) {
	if !filepath.IsAbs(parent) {
		return "", errUnsafe
	}
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	if err := checkDir(parent); err != nil {
		return "", err
	}
	dir := filepath.Join(parent, customName)
	if err := os.Mkdir(dir, 0o700); err == nil {
		f, err := os.OpenFile(filepath.Join(dir, marker), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(signature)
		if err = errors.Join(err, f.Close()); err != nil {
			return "", err
		}
	} else if !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if err := checkRoot(dir); err != nil {
		return "", err
	}
	for _, sub := range []string{"audio", "images", "thumbs", "requests"} {
		if err := checkDir(filepath.Join(dir, sub)); err != nil {
			return "", err
		}
	}
	if err := regular(filepath.Join(dir, "cover_colors.json")); err != nil {
		return "", err
	}
	return dir, nil
}

// Missing cache folders can be created lazily. Never follow links or
// junctions in their place.
func checkDir(dir string) error {
	st, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
		return errUnsafe
	}
	return nil
}

// The platform default already belongs to the app. Custom roots always
// have customName and must still be marked on each access, including trim.
func checkRoot(root string) error {
	if err := checkDir(root); err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(root), customName) {
		return nil
	}
	name := filepath.Join(root, marker)
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(len(signature)) {
		return errUnsafe
	}
	b, err := os.ReadFile(name)
	if err != nil || string(b) != signature {
		return errUnsafe
	}
	return nil
}

// CheckFile checks a file in a cache category or one of its hash buckets.
// Both the bucket and the file must be local, ordinary filesystem entries.
func CheckFile(dir, path string) error {
	if err := checkRoot(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	if sub := filepath.Dir(path); sub != dir {
		if filepath.Dir(sub) != dir || !bucket.MatchString(filepath.Base(sub)) {
			return errUnsafe
		}
		if err := checkDir(sub); err != nil {
			return err
		}
	}
	return regular(path)
}

func regular(path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return errUnsafe
	}
	return nil
}

// VisitFiles visits direct files only, optionally one hash bucket deep.
// Unknown entries are left alone. A real I/O error takes precedence over
// the notice so a failed clear can never be reported as successful.
func VisitFiles(dir string, buckets bool, visit func(string, fs.FileInfo) error) error {
	if err := checkRoot(filepath.Dir(dir)); err != nil {
		return err
	}
	if err := checkDir(dir); err != nil {
		return err
	}
	var result error
	record := func(err error) {
		if !errors.Is(err, fs.ErrNotExist) {
			result = clearResult(result, err)
		}
	}
	files := func(folder string) {
		entries, err := os.ReadDir(folder)
		record(err)
		for _, e := range entries {
			st, err := e.Info()
			if err != nil {
				record(err)
			} else if !st.Mode().IsRegular() {
				record(ErrUnrecognized)
			} else {
				record(visit(filepath.Join(folder, e.Name()), st))
			}
		}
	}
	if !buckets {
		files(dir)
		return result
	}
	entries, err := os.ReadDir(dir)
	record(err)
	for _, e := range entries {
		if !e.IsDir() || e.Type()&fs.ModeSymlink != 0 || !bucket.MatchString(e.Name()) {
			record(ErrUnrecognized)
			continue
		}
		files(filepath.Join(dir, e.Name()))
	}
	return result
}

// RemoveFile rechecks a candidate after a potentially long trim or scan.
// Root also confines the removal if a bucket is replaced during the scan.
func RemoveFile(dir, path string) error {
	if err := CheckFile(dir, path); err != nil {
		return err
	}
	base := filepath.Dir(dir)
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return err
	}
	return root.Remove(rel)
}

// WriteFile publishes an entry without ever opening a pre-existing .tmp
// file for writing. Callers verify the destination's format first.
func WriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ypm-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
