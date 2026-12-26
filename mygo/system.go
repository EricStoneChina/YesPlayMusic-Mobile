package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"github.com/qier222/YesPlayMusic/mygo/internal/app/online"
	"github.com/qier222/YesPlayMusic/mygo/internal/app/settings"
	"github.com/qier222/YesPlayMusic/mygo/internal/cache"
	models "github.com/qier222/YesPlayMusic/mygo/internal/model"
	"github.com/qier222/YesPlayMusic/mygo/internal/platform"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/pages"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/shell"
)

// appVersion is the version of the app, the one place it is written:
// plugins are checked against it and scripts/package.sh reads it from here.
const appVersion = "3.2.1"

// pick asks for a folder, or a .zip file. The e2e build answers without a
// dialog.
var pick = func(folder bool, post func(func()), done func(string)) {
	opts := mygo.OpenDialogOptions{Directory: folder}
	if !folder {
		opts.Filters = []mygo.FileFilter{{Name: "Zip", Extensions: []string{"zip"}}}
	}
	go func() {
		paths, err := mygo.Dialog.Open(opts)
		path := ""
		if err == nil && len(paths) > 0 {
			path = paths[0]
		}
		post(func() { done(path) })
	}()
}

// openURL opens a web page in the browser; the e2e build only logs it.
var openURL = func(url string) { go func() { _ = mygo.Shell.OpenExternal(url) }() }

func system(post func(func()), window func() *mygo.Window, dataDir string) pages.System {
	history := platform.NewSearches(dataDir)
	return pages.System{
		OpenURL:      func(url string) { openURL(url) },
		OpenPath:     func(path string) { go func() { _ = mygo.Shell.OpenPath(path) }() },
		PickFolder:   func(done func(string)) { pick(true, post, done) },
		PickZip:      func(done func(string)) { pick(false, post, done) },
		Copy:         func(text string) { mygo.Clipboard.WriteText(text) },
		Post:         post,
		NewWebView:   func(o mygo.WebViewOptions) (*mygo.WebView, error) { return window().NewWebView(o) },
		LoadSearches: history.Load,
		SaveSearches: history.Save,
	}
}

// cacheRoot is the user's choice, not a directory to clear.
func cacheRoot(chosen, def string) string {
	if strings.TrimSpace(chosen) == "" {
		return def
	}
	return filepath.Clean(chosen)
}

// sameDir tells whether a and b are one folder; Windows ignores case.
func sameDir(a, b string, caseInsensitive bool) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

type cacheLocation struct {
	parent, dir       string // only parent is saved, empty for the platform default
	kept, unavailable bool
}

// Resolve the preference before constructing any cache, including those
// trimmed at startup. Old preferences name arbitrary folders. Never adopt
// their contents or interpret an unmarked folder as a cache.
func locateCache(chosen, def string) cacheLocation {
	parent := cacheRoot(chosen, def)
	if sameDir(parent, def, runtime.GOOS == "windows") {
		return cacheLocation{dir: def}
	}
	dir, err := cache.CustomDir(parent)
	if err != nil {
		// Keep the preference so a disconnected drive can return, and
		// leave Reset available while the default is in use.
		return cacheLocation{parent: parent, dir: def, unavailable: true}
	}
	loc := cacheLocation{parent: parent, dir: dir}
	for _, name := range []string{"images", "thumbs", "audio", "requests", "cover_colors.json", "cover_colors.json.tmp"} {
		if _, err := os.Lstat(filepath.Join(parent, name)); !os.IsNotExist(err) {
			loc.kept = true
			break
		}
	}
	return loc
}

// caches measures and clears what the app keeps, off the main thread.
func caches(post func(func()), space *cache.Space, colors *cache.Colors, data *online.Data, prefs *settings.Settings, def string, current cacheLocation) pages.Caches {
	audio, thumbs := space.Audio, space.Thumbs
	space.Others = data.Size
	space.TrimSoon()
	var busy atomic.Bool
	clearKinds := func(kinds []models.CacheKind) pages.CacheResult {
		result := pages.CacheOK
		for _, k := range kinds {
			var err error
			switch k {
			case models.CacheImages:
				err = thumbs.Clear()
			case models.CacheAudio:
				err = audio.Clear()
			case models.CacheAPI:
				err = data.Clear()
			case models.CacheColors:
				err = colors.Clear()
			}
			switch err {
			case nil:
			case cache.ErrUnrecognized:
				result = pages.CacheFilesKept
			default:
				return pages.CacheFailed
			}
		}
		return result
	}
	c := pages.Caches{
		Limit: prefs.CacheLimit,
		SetLimit: func(n int64) {
			prefs.SetCacheLimit(n)
			space.SetLimit(n)
		},
		Sizes: func(done func(models.CacheSizes)) {
			go func() {
				c := models.CacheSizes{
					models.CacheImages: thumbs.Size(), models.CacheAudio: audio.Size(),
					models.CacheAPI: data.Size(), models.CacheColors: colors.Size(),
				}
				post(func() { done(c) })
			}()
		},
		Clear: func(kinds []models.CacheKind, done func(pages.CacheResult)) {
			if !busy.CompareAndSwap(false, true) {
				done(pages.CacheFailed)
				return
			}
			go func() {
				result := clearKinds(kinds)
				post(func() {
					busy.Store(false)
					done(result)
				})
			}()
		},
	}
	if runtime.GOOS == "windows" {
		c.Root = func() string { return current.dir }
		c.Custom = func() bool { return current.parent != "" }
		c.Move = func(dir string, done func(pages.CacheResult)) {
			if !busy.CompareAndSwap(false, true) {
				done(pages.CacheFailed)
				return
			}
			from := current
			finish := func(loc cacheLocation, result pages.CacheResult) {
				post(func() {
					current = loc
					busy.Store(false)
					done(result)
				})
			}
			go func() {
				parent := cacheRoot(dir, def)
				if !from.unavailable && (sameDir(parent, cacheRoot(from.parent, def), true) || sameDir(parent, from.dir, true)) {
					finish(from, pages.CacheUnchanged)
					return
				}
				next := locateCache(parent, def)
				if next.unavailable || !writableCache(next.dir) {
					finish(from, pages.CacheFailed)
					return
				}
				result := pages.CacheOK
				if !sameDir(next.dir, from.dir, true) {
					result = clearKinds([]models.CacheKind{models.CacheImages, models.CacheAudio, models.CacheAPI, models.CacheColors})
					if result == pages.CacheFailed {
						finish(from, result)
						return
					}
				}
				if err := prefs.SetCacheDir(next.parent); err != nil {
					finish(from, pages.CacheFailed)
					return
				}
				audio.SetDir(next.dir)
				thumbs.SetDir(next.dir)
				colors.SetDir(next.dir)
				data.SetDir(filepath.Join(next.dir, "requests"))
				if next.kept || from.kept {
					result = pages.CacheFilesKept
				}
				finish(next, result)
			}()
		}
	}
	return c
}

// Test the actual destination before deleting anything from the old one.
func writableCache(dir string) bool {
	if os.MkdirAll(dir, 0o755) != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".ypm-probe-*")
	if err != nil {
		return false
	}
	err = f.Close()
	return os.Remove(f.Name()) == nil && err == nil
}

// nowPlaying shows what plays in the system's media controls; the e2e
// build only tells it, to keep the controls and the media keys of who
// uses the computer.
var nowPlaying shell.Media = systemMedia{}

type systemMedia struct{}

func (systemMedia) Show(i shell.MediaInfo) {
	state := mygo.PlaybackPaused
	if i.Playing {
		state = mygo.PlaybackPlaying
	}
	mygo.NowPlaying.Set(mygo.NowPlayingInfo{
		Title: i.Title, Artists: i.Artists, Album: i.Album, Artwork: i.Art,
		Duration: i.Duration, Position: i.Position, State: state,
		Commands: mygo.MediaPlay | mygo.MediaPause | mygo.MediaStop | mygo.MediaNext | mygo.MediaPrevious | mygo.MediaSeek,
	})
}

func (systemMedia) Clear() { mygo.NowPlaying.Clear() }

// listenToMedia runs the commands of the media keys and the controls.
var listenToMedia = func(run func(shell.MediaCommand, time.Duration)) {
	mygo.NowPlaying.OnCommand(func(cmd mygo.MediaCommand, pos time.Duration) {
		switch cmd {
		case mygo.MediaPlay:
			run(shell.MediaPlay, pos)
		case mygo.MediaPause:
			run(shell.MediaPause, pos)
		case mygo.MediaStop:
			run(shell.MediaStop, pos)
		case mygo.MediaNext:
			run(shell.MediaNext, pos)
		case mygo.MediaPrevious:
			run(shell.MediaPrevious, pos)
		case mygo.MediaSeek:
			run(shell.MediaSeek, pos)
		}
	})
}

// startMedia starts what serves the media controls apart from mygo, with
// what they may ask beyond the media keys: Linux's MPRIS.
var startMedia func(app shell.App, post func(func()), raise, quit func())

// mediaArt reads a cover for the controls, as a JPEG.
func mediaArt(load func(string, int) (image.Image, error), post func(func())) func(string, func([]byte)) {
	return func(cover string, done func([]byte)) {
		if cover == "" {
			done(nil)
			return
		}
		go func() {
			var out []byte
			if img, err := load(cover, 600); err == nil {
				var b bytes.Buffer
				if jpeg.Encode(&b, img, &jpeg.Options{Quality: 88}) == nil {
					out = b.Bytes()
				}
			}
			post(func() { done(out) })
		}()
	}
}

// notifier shows the system's notifications; the e2e build only tells
// them, to keep out of the way of who uses the computer.
var notifier shell.Notifier = systemNotifier{}

type systemNotifier struct{}

// Notify shows a silent banner, which replaces the one before it, as
// Flutter's do.
func (systemNotifier) Notify(n shell.TrackNotice) {
	note := mygo.NewNotification(mygo.NotificationOptions{ID: n.ID, Title: n.Title, Body: n.Body, Image: n.Art, Silent: true})
	go func() {
		if err := note.Show(); err != nil {
			log.Printf("notification: %v", err)
		}
	}()
}

// registerAppID names the app to the system before a window opens.
var registerAppID func(dataDir string)
