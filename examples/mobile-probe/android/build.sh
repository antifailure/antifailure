#!/usr/bin/env bash
# Builds the Android probe app into a signed, installable APK, with no Gradle.
#
# Gradle would pull a daemon, a wrapper, a lockfile and a network fetch into a
# repository that needs none of them. An APK is a zip holding a binary
# manifest, a resource table and a dex file, and the Android SDK ships every
# tool that makes those. So this script is the whole build: link, compile,
# dex, align, sign.
#
# It needs an Android SDK with build-tools and a platform android.jar, and a
# JDK. Both are found rather than assumed, and a missing one is named.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="${1:-$here/build}"
source "$here/../build-report.sh"
start_build android

# Remove both files before setup so a blocked build cannot leave an old APK.
sdk="${ANDROID_HOME:-${ANDROID_SDK_ROOT:-$HOME/Library/Android/sdk}}"
rm -f "$out/probe.apk" "$out/probe.apk.idsig"
[ -d "$sdk" ] || blocked "Set ANDROID_HOME to the Android SDK folder."

# The newest build-tools and the newest platform, rather than a pinned pair.
# A pinned version is a version somebody has to install; the tools here are
# stable across releases for a build this small.
buildtools="$(ls -d "$sdk"/build-tools/*/ 2>/dev/null | sort -V | tail -1)" ||
  blocked "Install Android SDK build-tools."
platform_dir="$(ls -d "$sdk"/platforms/*/ 2>/dev/null | sort -V | tail -1)" ||
  blocked "Install an Android SDK platform."
androidjar="${platform_dir}android.jar"
[ -f "$androidjar" ] || blocked "Install an Android SDK platform with android.jar."
for tool in aapt2 d8 zipalign apksigner; do
  [ -x "$buildtools/$tool" ] || blocked "Install Android SDK build-tools with $tool."
done
# macOS provides launchers even when there is no JDK.
javac -version >/dev/null 2>&1 || blocked "Install a JDK and put a working javac on PATH."
keytool -help >/dev/null 2>&1 || blocked "Install a JDK and put a working keytool on PATH."
command -v zip >/dev/null || blocked "Install zip and put it on PATH."

# The output folder is the caller's: `build.sh ~/Desktop` used to delete the
# Desktop. Everything the build needs on the way, the throwaway keystore
# included, goes into a folder of its own, and only probe.apk is written to
# "$out". Removing files there by name would still take the caller's own, such
# as the debug.keystore of `build.sh ~/.android`.
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/classes"

# 1. Link the manifest into a base APK. No res/ directory: every view is built
#    in code, so there is no layout or string table to compile, and that keeps
#    aapt2's two stage compile-then-link down to just the link.
"$buildtools/aapt2" link \
  --manifest "$here/AndroidManifest.xml" \
  -I "$androidjar" \
  --min-sdk-version 24 \
  --target-sdk-version 36 \
  -o "$work/base.apk"

# 2. Compile against the framework, not against a runtime. android.jar carries
#    only signatures, which is exactly right: the real implementations live on
#    the device.
#
#    android.jar goes on the CLASSPATH rather than the bootclasspath. A JDK 9
#    and later javac refuses -bootclasspath alongside -source/-target ("option
#    --boot-class-path not allowed with target 11"), and the classpath is
#    sufficient here: every type this app names is an Android framework type,
#    and d8 reads the real framework from --lib at dex time anyway.
javac -nowarn -source 11 -target 11 \
  -classpath "$androidjar" \
  -d "$work/classes" \
  $(find "$here/src" -name '*.java')

# 3. Dex it. d8 desugars the lambda in MainActivity down to something a
#    minSdk 24 device runs.
#    The class files are collected one path at a time, because $work comes
#    from mktemp and TMPDIR may hold a space.
classes=()
while IFS= read -r -d '' f; do classes+=("$f"); done \
  < <(find "$work/classes" -name '*.class' -print0)
"$buildtools/d8" \
  --lib "$androidjar" \
  --min-api 24 \
  --output "$work" \
  "${classes[@]}"

# 4. Add the dex to the APK. `zip -j` so it lands at the archive root, which is
#    where the runtime looks for it.
(cd "$work" && zip -q -j base.apk classes.dex)

# 5. Align, then sign. Alignment must come BEFORE signing: zipalign rewrites
#    entry offsets, so aligning a signed APK invalidates the signature it just
#    moved. This ordering is the one people get backwards.
"$buildtools/zipalign" -f 4 "$work/base.apk" "$work/probe-aligned.apk"

# A throwaway keystore generated on the spot. A debug signature is all an
# emulator install requires, and generating it here means no key is committed
# and no key has to be found.
keystore="$work/debug.keystore"
keytool -genkeypair \
  -keystore "$keystore" -storepass android -keypass android \
  -alias probe -keyalg RSA -keysize 2048 -validity 10000 \
  -dname "CN=Antifailure Probe, OU=Examples, O=Antifailure, C=US"

"$buildtools/apksigner" sign \
  --ks "$keystore" --ks-pass pass:android --key-pass pass:android \
  --ks-key-alias probe \
  --out "$work/probe.apk" \
  "$work/probe-aligned.apk"

# apksigner can write a signature file beside its output, so it signs in $work.
mv "$work/probe.apk" "$out/probe.apk"
if [ -f "$work/probe.apk.idsig" ]; then mv "$work/probe.apk.idsig" "$out/probe.apk.idsig"; fi
echo "$out/probe.apk"
