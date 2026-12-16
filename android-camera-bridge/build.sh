#!/usr/bin/env bash
# Builds bridge.apk with plain SDK tools (no Gradle). Run inside `nix-shell`
# from the repo root, which provides ANDROID_JAR, BUILD_TOOLS and a JDK.
set -euo pipefail
cd "$(dirname "$0")"
: "${ANDROID_JAR:?run inside nix-shell}" "${BUILD_TOOLS:?run inside nix-shell}"
VERSION_CODE="${VERSION_CODE:-$(date +%s)}"
OUT=build
rm -rf "$OUT" && mkdir -p "$OUT/classes" "$OUT/dex"

# Debug signing key, generated once and kept so updates install over the old app.
KS=.keystore
[[ -f $KS ]] || keytool -genkeypair -keystore "$KS" -storepass android -keypass android \
  -alias bridge -keyalg RSA -keysize 2048 -validity 36500 -dname CN=pixel-kvm >/dev/null 2>&1

"$BUILD_TOOLS/aapt2" link -o "$OUT/base.apk" -I "$ANDROID_JAR" --manifest AndroidManifest.xml \
  --min-sdk-version 29 --target-sdk-version 35 --version-code "$VERSION_CODE" --version-name 1.0
javac -Xlint:-options -source 17 -target 17 -classpath "$ANDROID_JAR" -d "$OUT/classes" $(find src -name '*.java')
"$BUILD_TOOLS/d8" --release --min-api 29 --lib "$ANDROID_JAR" --output "$OUT/dex" $(find "$OUT/classes" -name '*.class')
cp "$OUT/base.apk" "$OUT/unsigned.apk"
(cd "$OUT/dex" && zip -q ../unsigned.apk classes.dex)
"$BUILD_TOOLS/zipalign" -f 4 "$OUT/unsigned.apk" "$OUT/aligned.apk"
"$BUILD_TOOLS/apksigner" sign --v4-signing-enabled false --ks "$KS" --ks-pass pass:android --out bridge.apk "$OUT/aligned.apk"
rm -rf "$OUT"
echo "built $(pwd)/bridge.apk"
