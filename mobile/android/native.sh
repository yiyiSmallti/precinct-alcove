#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
ndk=${ANDROID_NDK_HOME:-$ANDROID_HOME/ndk/28.2.13676358}
case "$(uname -s)" in
 Darwin) host=darwin-x86_64 ;;
 Linux) host=linux-x86_64 ;;
esac
bin="$ndk/toolchains/llvm/prebuilt/$host/bin"
# WebRTC (pion) lists the phone's interfaces through wlynxg/anet, which links to
# net.zoneCache by name; Go 1.23 and later refuse that without -checklinkname=0.
for abi in ${ABIS:-arm64-v8a armeabi-v7a x86_64 x86}; do
    case "$abi" in
      arm64-v8a) arch=arm64; target=aarch64-linux-android ;;
      armeabi-v7a) arch=arm; target=armv7a-linux-androideabi ;;
      x86_64) arch=amd64; target=x86_64-linux-android ;;
      x86) arch=386; target=i686-linux-android ;;
      *) exit 2 ;;
    esac
    mkdir -p "build/lib/$abi"
    GOOS=android GOARCH=$arch CC="$bin/${target}26-clang" CGO_ENABLED=1 \
      go build -trimpath -buildvcs=false -buildmode=c-shared -ldflags="-s -w -checklinkname=0 -extldflags=-Wl,-z,max-page-size=16384" -o "build/lib/$abi/libalcovemesh.so" ./native
done
