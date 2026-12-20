#!/bin/sh
# Builds the Android preview with MyGo. The target is arm64 for a modern ARM
# Android device. The configuration deliberately ships no 32-bit ABI yet.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
platform=${1:-android/arm64}
version=$(sed -n 's/^const appVersion = "\(.*\)"$/\1/p' "$here/system.go")

cd "$here"
if [ -n "${MEDIAKIT_ANDROID_JAR:-}" ]; then
  ./scripts/stage_android_libmpv.sh
fi
if [ ! -f resources/libmpv.so ]; then
  printf '%s\n' 'warning: resources/libmpv.so is absent; the APK will start without playback' >&2
  printf '%s\n' '         set MEDIAKIT_ANDROID_JAR to stage the ARM64 media-kit artifact' >&2
fi
if [ -n "${MYGO_CLI:-}" ]; then
  exec "$MYGO_CLI" build -platform "$platform" -version "$version"
fi
if command -v mygo >/dev/null 2>&1; then
  exec mygo build -platform "$platform" -version "$version"
fi
exec go run github.com/egoist/mygo/cmd/mygo@v1.0.0-beta.13 build \
  -platform "$platform" \
  -version "$version"
