#!/usr/bin/env bash
# JDK 17, SDK platform 35, Build Tools 35.0.0. No Android Studio required.
set -euo pipefail
cd "$(dirname "$0")"
sdk=${ANDROID_HOME:?Set ANDROID_HOME to the Android SDK directory}
tools="$sdk/build-tools/${BUILD_TOOLS:-35.0.0}"
platform="$sdk/platforms/android-35/android.jar"
mkdir -p build/deps
work=$(mktemp -d "$PWD/build/tmp.XXXXXXXX")
trap 'rm -rf "$work"' EXIT

fetch() {
    local file="build/deps/${1##*/}"
    if [[ ! -f "$file" ]]; then
        # Maven Central answers 429 for a while when a CI address asked too
        # much: 7 retries, 1 s apart and then twice as long each time, take
        # about 2 minutes. A longer Retry-After counts, up to 10 minutes.
        curl --fail --silent --show-error --location --retry 7 --retry-max-time 600 "https://repo.maven.apache.org/maven2/$1" -o "$work/download"
        echo "$2  $work/download" | shasum -a 256 -c -
        mv "$work/download" "$file"
    fi
    echo "$2  $file" | shasum -a 256 -c -
}
fetch org/bouncycastle/bcprov-jdk18on/1.80/bcprov-jdk18on-1.80.jar e8ad209f8c58d291a37ca9750e9e9fac60596956c983e49dd8282381dd8b3249
fetch com/google/zxing/core/3.5.3/core-3.5.3.jar 8d8064c1636fdaef7189dd9055c7d59950a8940a12f2293956446ec3c109fd82
bc=build/deps/bcprov-jdk18on-1.80.jar
qr=build/deps/core-3.5.3.jar
if [[ ${1:-} == test ]]; then
    fetch org/json/json/20250107/json-20250107.jar 85d4c1ab192d3117fd02c7fff1ec0fe63ade45cf56def7fe950ef060cf06e99f
    javac -encoding UTF-8 -cp "build/deps/*:$platform" -d "$work" src/{Remote,Mesh,Demo,Strings,RuntimeNames,ConnectionLog,Capabilities,Outbox,ContactFaces,Rules,TerminalPrefs,AppUpdater,Prefs,WebLinks,OfflineCache,Dictation,Checkup,Rows,Blocks,Turns,Transcript,Needs,AlertPlan,ChatCache,ScreenTouch,ScreenInputWatch,ScreenKeys,ScreenTyping,ScreenFrames,ScreenHealth,ScreenFreeze,ScreenRetry,ScreenOptions,ScreenRelay,Rooms}.java \
        test/*.java
    # android.jar only lends its interfaces, such as SharedPreferences.
    export ALCOVE_ANDROID_TEST_CP="$work:$PWD/build/deps/*:$platform"
    go test -count=1 -v ./test
    exit
fi

./native.sh
./web-assets.sh "$work/assets"
mkdir -p "$work/res/drawable-nodpi" "$work/classes" "$work/dex"
cp -R res/. "$work/res/"
cp ../ios/AlcoveMobile/Assets.xcassets/AppIcon.appiconset/icon-1024.png "$work/res/drawable-nodpi/alcove.png"
"$tools/aapt2" compile --dir "$work/res" -o "$work/res.zip"
# A release build takes its version from the desktop release it ships with.
version=()
if [[ -n ${ALCOVE_VERSION_NAME:-} ]]; then
    version=(--replace-version --version-name "$ALCOVE_VERSION_NAME" --version-code "${ALCOVE_VERSION_CODE:?}")
fi
"$tools/aapt2" link -A "$work/assets" -I "$platform" --manifest AndroidManifest.xml --java "$work" \
    ${version[@]+"${version[@]}"} -o "$work/base.apk" "$work/res.zip"
javac -encoding UTF-8 -source 8 -target 8 -bootclasspath "$platform:$tools/core-lambda-stubs.jar" \
    -cp "$bc:$qr" -d "$work/classes" src/*.java "$work/cloud/precinct/alcovego/R.java"
jar cf "$work/app.jar" -C "$work/classes" .
java -cp "$tools/lib/d8.jar" com.android.tools.r8.R8 --release --min-api 26 \
    --lib "$platform" --pg-conf rules.pro --output "$work/dex" "$work/app.jar" "$bc" "$qr"
(cd "$work/dex" && zip -q ../base.apk classes*.dex)
for abi in ${ABIS:-arm64-v8a armeabi-v7a x86_64 x86}; do
  (cd build && zip -q "$work/base.apk" "lib/$abi/libalcovemesh.so")
done
"$tools/zipalign" -P 16 -f 4 "$work/base.apk" "$work/aligned.apk"

# Local test builds use a dedicated, untracked signing key. Never use it for distribution.
if [[ -z ${ALCOVE_KEYSTORE:-} ]]; then
    ALCOVE_KEYSTORE=build/preview.keystore
    ALCOVE_ALIAS=preview
    export ALCOVE_STORE_PASS=android ALCOVE_KEY_PASS=android
    if [[ ! -f "$ALCOVE_KEYSTORE" ]]; then
        keytool -genkeypair -keystore "$ALCOVE_KEYSTORE" -storepass:env ALCOVE_STORE_PASS \
            -alias preview -keyalg RSA -keysize 3072 -validity 10000 -dname "CN=AlcoveGO Local Preview"
    fi
fi
out=build/AlcoveGO.apk
"$tools/apksigner" sign --ks "$ALCOVE_KEYSTORE" --ks-key-alias "${ALCOVE_ALIAS:?}" \
    --ks-pass env:ALCOVE_STORE_PASS --key-pass env:ALCOVE_KEY_PASS --out "$work/signed.apk" "$work/aligned.apk"
"$tools/apksigner" verify --verbose "$work/signed.apk"
mv "$work/signed.apk" "$out"
shasum -a 256 "$out"
