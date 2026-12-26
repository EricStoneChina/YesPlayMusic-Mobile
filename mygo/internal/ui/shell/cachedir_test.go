package shell_test

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/qier222/YesPlayMusic/mygo/internal/model"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/l10n"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/pages"
	"github.com/qier222/YesPlayMusic/mygo/internal/ui/shell"
)

func TestTheCachesMoveAndComeBack(t *testing.T) {
	w := open(t)
	root, moves := `C:\Users\me\AppData\Local\YesPlayMusic`, []string{}
	w.app.Caches.Root = func() string { return root }
	w.app.Caches.Custom = func() bool { return root != `C:\Users\me\AppData\Local\YesPlayMusic` }
	w.app.Caches.Move = func(dir string, done func(pages.CacheResult)) {
		moves = append(moves, dir)
		if dir == "" {
			dir = `C:\Users\me\AppData\Local\YesPlayMusic`
		}
		if dir == root {
			done(pages.CacheUnchanged)
			return
		}
		root = dir
		done(pages.CacheOK)
	}
	w.Close()
	w.Tester = ui.NewTester(shell.View(w.app), width, height)
	w.step(0)
	w.click("设置")
	w.until(func() bool { return w.HasText(`C:\Users\me\AppData\Local\YesPlayMusic`) })
	if w.HasExactText("重置") {
		t.Fatal("reset shows for the default folder")
	}
	w.pick = `D:\Cache`
	w.clickScrolled("更改")
	if !w.HasText("已更改缓存文件夹") || !w.HasExactText(`D:\Cache`) {
		t.Fatalf("shows %q", w.Texts())
	}
	w.clickScrolled("重置")
	if len(moves) != 2 || moves[1] != "" || w.HasExactText("重置") {
		t.Fatalf("moves %q; shows %q", moves, w.Texts())
	}
	w.pick = ""
	w.clickScrolled("更改")
	if len(moves) != 2 {
		t.Fatalf("a cancelled pick moved: %q", moves)
	}
}

func TestCacheFailuresDoNotAnnounceSuccess(t *testing.T) {
	w := openWith(t, nil, func(app *shell.App) {
		app.Caches.Root = func() string { return "fixture" }
		app.Caches.Custom = func() bool { return true }
		app.Caches.Move = func(dir string, done func(pages.CacheResult)) { done(pages.CacheFailed) }
		app.Caches.Clear = func(_ []model.CacheKind, done func(pages.CacheResult)) { done(pages.CacheFailed) }
	})
	w.click("设置")
	w.clickScrolled("重置")
	w.until(func() bool { return w.HasText(l10n.ToastActionFailed(l10n.StorageChangeFolder())) })
	if w.HasText(l10n.StorageFolderChanged()) || !w.HasExactText("fixture") {
		t.Fatal("a failed move claimed success")
	}
	w.clickScrolled("清除缓存")
	w.until(func() bool { return w.HasExactText("封面取色缓存") })
	w.click("清除")
	w.until(func() bool { return w.HasText(l10n.ToastActionFailed(l10n.StorageClearCache())) })
	if w.HasText("已清除 620 MB 缓存") {
		t.Fatal("a failed clear claimed success")
	}
}

func TestCacheClearReportsPreservedFiles(t *testing.T) {
	w := openWith(t, nil, func(app *shell.App) {
		app.Caches.Clear = func(_ []model.CacheKind, done func(pages.CacheResult)) { done(pages.CacheFilesKept) }
	})
	w.click("设置")
	w.clickScrolled("清除缓存")
	w.until(func() bool { return w.HasExactText("封面取色缓存") })
	w.click("清除")
	w.until(func() bool { return w.HasText(l10n.StorageFilesKept()) })
	if w.HasText(l10n.StorageCleared(l10n.Bytes(620<<20))) || w.HasText(l10n.ToastActionFailed(l10n.StorageClearCache())) {
		t.Fatal("a partial clear reported an incorrect result")
	}
}
