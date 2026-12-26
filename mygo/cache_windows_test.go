package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/qier222/YesPlayMusic/mygo/internal/app/online"
	"github.com/qier222/YesPlayMusic/mygo/internal/app/settings"
	"github.com/qier222/YesPlayMusic/mygo/internal/cache"
	models "github.com/qier222/YesPlayMusic/mygo/internal/model"
	"github.com/qier222/YesPlayMusic/mygo/internal/platform"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/pages"
)

type cacheTestApp struct {
	pages.Caches
	prefs  *settings.Settings
	space  *cache.Space
	colors *cache.Colors
	data   *online.Data
	loc    cacheLocation
}

func startTestCaches(t *testing.T, home string) *cacheTestApp {
	t.Helper()
	def := filepath.Join(home, "default")
	prefs := settings.New(platform.NewPrefsFile(filepath.Join(home, "settings")))
	loc := locateCache(prefs.CacheDir(), def)
	space := cache.NewSpace(cache.NewAudio(loc.dir), cache.NewThumbs(loc.dir), prefs.CacheLimit())
	colors := cache.NewColors(loc.dir)
	data := &online.Data{Dir: filepath.Join(loc.dir, "requests")}
	c := caches(func(f func()) { f() }, space, colors, data, prefs, def, loc)
	return &cacheTestApp{c, prefs, space, colors, data, loc}
}

func (app *cacheTestApp) move(t *testing.T, dir string, want pages.CacheResult) {
	t.Helper()
	done := make(chan pages.CacheResult, 1)
	app.Move(dir, func(r pages.CacheResult) { done <- r })
	select {
	case result := <-done:
		if result != want {
			t.Fatalf("move result %v, want %v", result, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cache move did not complete")
	}
}

func (app *cacheTestApp) clear(t *testing.T, want pages.CacheResult) {
	t.Helper()
	done := make(chan pages.CacheResult, 1)
	app.Clear([]models.CacheKind{models.CacheImages, models.CacheAudio, models.CacheAPI, models.CacheColors}, func(r pages.CacheResult) { done <- r })
	select {
	case result := <-done:
		if result != want {
			t.Fatalf("clear result %v, want %v", result, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("clear did not complete")
	}
}

func cachePlaceholder(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// Include names that look just like app entries. They must not be claimed
// on the strength of a folder choice, a hash-shaped name or a JSON schema.
func personalFiles(t *testing.T, root string) func() {
	t.Helper()
	keep := map[string][]byte{}
	for i, name := range []string{
		"images/family.jpg", "thumbs/nested/notes", "audio/more/music.mp3",
		"requests/personal.json", "requests/aaaaaaaa/" + strings.Repeat("1", 24) + ".json",
		"audio/1234abcd/" + strings.Repeat("2", 24) + ".mp3",
		"images/" + strings.Repeat("a", 32), "thumbs/" + strings.Repeat("b", 32) + "-48.jpg",
		"images/123.tmp", "cover_colors.json", "cover_colors.json.tmp",
	} {
		p := filepath.Join(root, name)
		keep[p] = []byte{0, 0xff, byte(i), '\r', '\n', 0x80}
		if name == "cover_colors.json" {
			keep[p] = []byte(`{"v":2,"entries":{"private":1}}`)
		}
		cachePlaceholder(t, p, keep[p])
		old := time.Now().Add(-180 * 24 * time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	return func() {
		t.Helper()
		for path, want := range keep {
			got, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("personal file changed: %s (%v)", filepath.Base(path), err)
			}
		}
	}
}

func (app *cacheTestApp) seed(t *testing.T) {
	t.Helper()
	root := app.Root()
	if app.space.Audio.Dir != filepath.Join(root, "audio") || app.data.Dir != filepath.Join(root, "requests") {
		t.Fatal("caches disagree on the active folder")
	}
	src := filepath.Join(t.TempDir(), "placeholder.mp3")
	cachePlaceholder(t, src, []byte("synthetic audio placeholder"))
	song := cache.Found{Key: "fixture/one", File: src, Size: 27, Meta: map[string]any{"at": float64(time.Now().UnixMilli())}, Played: time.Now()}
	if n, _ := app.space.Audio.Adopt(t.Context(), []cache.Found{song}); n != 1 {
		t.Fatal("audio not cached")
	}
	cachePlaceholder(t, filepath.Join(root, "images", strings.Repeat("0", 32)), []byte("synthetic picture"))
	cachePlaceholder(t, filepath.Join(root, "thumbs", strings.Repeat("0", 32)+"-48.jpg"), []byte("synthetic thumbnail"))
	if err := app.colors.Save(map[string]uint32{"fixture": 0xff00}); err != nil {
		t.Fatal(err)
	}
	_, err := online.Get(app.data, "fixture/page", online.PolicyHome, func() (*int, error) { v := 1; return &v, nil })
	if err != nil {
		t.Fatal(err)
	}
	app.checkSizes(t, true)
}

func (app *cacheTestApp) checkSizes(t *testing.T, present bool) {
	t.Helper()
	done := make(chan models.CacheSizes, 1)
	app.Sizes(func(s models.CacheSizes) { done <- s })
	sizes := <-done
	for _, kind := range []models.CacheKind{models.CacheImages, models.CacheAudio, models.CacheAPI, models.CacheColors} {
		if (sizes[kind] > 0) != present {
			t.Errorf("kind %v has %d bytes, want present %v", kind, sizes[kind], present)
		}
	}
}

func TestWindowsCacheChoiceClearMoveResetAndRestart(t *testing.T) {
	home := t.TempDir()
	first, second := filepath.Join(home, "first"), filepath.Join(home, "second")
	checkFirst, checkSecond := personalFiles(t, first), personalFiles(t, second)
	app := startTestCaches(t, home)
	def := app.Root()
	app.seed(t)
	app.move(t, first, pages.CacheFilesKept)
	dir := app.Root()
	if !app.Custom() || filepath.Dir(dir) != first || app.prefs.CacheDir() != first {
		t.Fatal("the selected folder must only be the parent")
	}
	app.move(t, first, pages.CacheUnchanged)
	app.move(t, dir, pages.CacheUnchanged)
	app.checkSizes(t, false)
	app.seed(t)
	checkFirst()
	app = startTestCaches(t, home)
	if app.Root() != dir || !app.loc.kept || app.loc.unavailable {
		t.Fatal("restart lost the verified directory or preservation notice")
	}
	app.checkSizes(t, true)
	app.clear(t, pages.CacheOK)
	app.checkSizes(t, false)
	checkFirst()
	app.seed(t)
	app.move(t, second, pages.CacheFilesKept)
	if filepath.Dir(app.Root()) != second || app.prefs.CacheDir() != second || cache.NewAudio(dir).Size() != 0 ||
		cache.NewColors(dir).Size() != 0 || cache.NewThumbs(dir).Size() != 0 ||
		(&online.Data{Dir: filepath.Join(dir, "requests")}).Size() != 0 {
		t.Fatal("move left old cache data or published the wrong folder")
	}
	checkFirst()
	app.seed(t)
	app.move(t, "", pages.CacheFilesKept)
	if app.Root() != def || app.Custom() || app.prefs.CacheDir() != "" {
		t.Fatal("reset failed")
	}
	app = startTestCaches(t, home)
	if app.Root() != def || app.Custom() {
		t.Fatal("reset did not survive restart")
	}
	app.checkSizes(t, false)
	checkFirst()
	checkSecond()
}

func TestWindowsLegacyCacheChoiceAndInvalidDestination(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "old")
	check := personalFiles(t, parent)
	if err := platform.NewPrefsFile(filepath.Join(home, "settings")).Save(platform.Prefs{CacheDir: parent}); err != nil {
		t.Fatal(err)
	}
	app := startTestCaches(t, home)
	if !app.loc.kept || filepath.Dir(app.Root()) != parent {
		t.Fatal("legacy cache was not isolated")
	}
	app.space.Trim()
	app.data.Trim()
	app.data.Invalidate("")
	app.space.Audio.Invalidate("")
	app.clear(t, pages.CacheOK)
	check()
	app.seed(t)
	old := app.Root()
	bad := filepath.Join(home, "occupied")
	foreign := filepath.Join(bad, filepath.Base(old))
	checkForeign := personalFiles(t, foreign)
	app.move(t, bad, pages.CacheFailed)
	if app.Root() != old || app.prefs.CacheDir() != parent {
		t.Fatal("failed move changed the preference")
	}
	app.checkSizes(t, true)
	checkForeign()
	check()
	if err := app.prefs.SetCacheDir(bad); err != nil {
		t.Fatal(err)
	}
	app = startTestCaches(t, home)
	if !app.loc.unavailable || app.Root() != filepath.Join(home, "default") || !app.Custom() {
		t.Fatal("unverified destination was used on restart")
	}
	app.move(t, "", pages.CacheOK)
	checkForeign()
	check()
}

func TestWindowsCacheClearFailureDoesNotCommitMove(t *testing.T) {
	home := t.TempDir()
	app := startTestCaches(t, home)
	parent := filepath.Join(home, "choice")
	app.move(t, parent, pages.CacheOK)
	root := app.Root()
	app.seed(t)
	// Windows refuses deletion of a file opened without FILE_SHARE_DELETE.
	f, err := os.Open(filepath.Join(root, "images", strings.Repeat("0", 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	app.clear(t, pages.CacheFailed)
	app.move(t, "", pages.CacheFailed)
	if app.Root() != root || app.prefs.CacheDir() != parent || startTestCaches(t, home).Root() != root {
		t.Fatal("clear failure changed the active or saved folder")
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	app.clear(t, pages.CacheOK)
	app.checkSizes(t, false)
	app.move(t, "", pages.CacheOK)
}

func TestWindowsCacheSettingFailureKeepsPreviousLocation(t *testing.T) {
	home := t.TempDir()
	app := startTestCaches(t, home)
	first := filepath.Join(home, "first")
	app.move(t, first, pages.CacheOK)
	prev := app.Root()
	file := platform.NewPrefsFile(filepath.Join(home, "settings"))
	f, err := os.Open(file.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	app.move(t, filepath.Join(home, "second"), pages.CacheFailed)
	if app.Root() != prev || app.prefs.CacheDir() != first || startTestCaches(t, home).Root() != prev {
		t.Fatal("an unsaved change was published")
	}
	app.seed(t)
}
