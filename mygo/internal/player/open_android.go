//go:build android

package player

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/ebitengine/purego"
)

// Android's libmpv is packaged as libmpv.so. Keep its loader separate from the
// desktop loader because Android does not use Linux's libmpv.so.2 SONAME or
// filesystem layout.
func openLibrary() (uintptr, error) {
	var errs []error
	// MyGo extracts APK assets to MYGO_RESOURCES before starting Go. Loading
	// by absolute path is required because that directory is not a linker
	// search path. Keep the bare name as a fallback for an APK that installs
	// libmpv.so in Android's nativeLibraryDir.
	paths := []string{"libmpv.so"}
	if dir := os.Getenv("MYGO_RESOURCES"); dir != "" {
		paths = append([]string{filepath.Join(dir, "libmpv.so")}, paths...)
	}
	for _, path := range paths {
		lib, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err == nil {
			return lib, nil
		}
		errs = append(errs, err)
	}
	return 0, errors.Join(append([]error{errors.New("player: Android libmpv.so is unavailable")}, errs...)...)
}

func librarySymbol(lib uintptr, name string) (uintptr, error) { return purego.Dlsym(lib, name) }

// Android's C runtime already uses the C numeric locale.
func useCNumbers() {}
