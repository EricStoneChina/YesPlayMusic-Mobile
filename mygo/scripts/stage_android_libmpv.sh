#!/bin/sh
# Stage the ARM64 libmpv artifact used by the Android preview.
#
# The binary is intentionally not committed to the repository. Pass the
# media-kit Android AAR/JAR through MEDIAKIT_ANDROID_JAR. The archive must
# contain lib/arm64-v8a/libmpv.so. The extracted files become ordinary MyGo
# resources and are copied to the app's private resource directory at launch.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
jar=${MEDIAKIT_ANDROID_JAR:-}
if [ -z "$jar" ]; then
	printf '%s\n' 'MEDIAKIT_ANDROID_JAR is required, for example:' >&2
	printf '%s\n' '  MEDIAKIT_ANDROID_JAR=/path/default-arm64-v8a.jar ./scripts/stage_android_libmpv.sh' >&2
	exit 2
fi
if [ ! -f "$jar" ]; then
	printf 'Android media library archive not found: %s\n' "$jar" >&2
	exit 2
fi

command -v unzip >/dev/null 2>&1 || {
	printf '%s\n' 'unzip is required to stage the Android media library' >&2
	exit 2
}

out="$here/resources"
mkdir -p "$out"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/ypm-mpv.XXXXXX")
trap 'rm -rf "$tmp"' EXIT HUP INT TERM
unzip -q -o "$jar" 'lib/arm64-v8a/libmpv.so' 'lib/arm64-v8a/libmediakitandroidhelper.so' -d "$tmp"

for name in libmpv.so libmediakitandroidhelper.so; do
	file="$tmp/lib/arm64-v8a/$name"
	if [ -f "$file" ]; then
		cp "$file" "$out/$name"
	fi
done

if [ ! -f "$out/libmpv.so" ]; then
	printf '%s\n' 'The archive has no lib/arm64-v8a/libmpv.so' >&2
	exit 1
fi
printf 'Staged %s\n' "$out/libmpv.so"
