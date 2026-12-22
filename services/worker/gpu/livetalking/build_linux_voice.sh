#!/bin/sh
# Local-only developer build of the pinned eSpeak NG Linux voice from verified source.
set -eu
umask 077
PATH=/usr/bin:/bin
export PATH
unset LD_PRELOAD LD_LIBRARY_PATH PYTHONPATH PYTHONHOME ESPEAK_DATA_PATH VALGRIND
if [ "$(id -u)" -eq 0 ]; then
    printf '%s\n' 'Use an ordinary Linux user; no system install is performed.' >&2
    exit 2
fi
if [ "$#" -ne 2 ] || [ "$(uname -m)" != x86_64 ] || [ "$(uname -s)" != Linux ]; then
    printf '%s\n' 'Usage on Linux x86_64: sh build_linux_voice.sh <upstream-source.tar.gz> <new-output-directory>' >&2
    exit 2
fi
src=$(realpath -e -- "$1")
parent=$(realpath -e -- "$(dirname -- "$2")")
leaf=$(basename -- "$2")
case "$leaf" in ''|.|..|*[!a-zA-Z0-9_.-]*) printf '%s\n' 'Invalid output name.' >&2; exit 2;; esac
out="$parent/$leaf"
if [ "$out" = / ] || [ -e "$out" ] || [ -L "$out" ]; then
    printf '%s\n' 'Output must not exist.' >&2
    exit 2
fi
here=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
work=$(mktemp -d -- "$parent/.aether-voice-build.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT HUP INT TERM
if [ "$(stat -c '%u:%a' -- "$work")" != "$(id -u):700" ]; then
    printf '%s\n' 'Staging requires an owner-private Linux filesystem (UID/mode 0700); no permission fallback.' >&2
    exit 2
fi
mkdir -- "$work/source" "$work/voice" "$work/voice/espeak-ng-data" "$work/voice/licenses"
cp -- "$src" "$work/exact-source.tar.gz"
expected=cd83f84c4e495f281ac14e919aecf2834306ec1ea1b498de8ef6000f3a0f90de
printf '%s  %s\n' "$expected" "$work/exact-source.tar.gz" | sha256sum --check --status
# Only the pinned source archive is ever parsed or executed.
tar --extract --gzip --no-same-owner --no-same-permissions --strip-components=1 \
    --file="$work/exact-source.tar.gz" --directory="$work/source"
patch --batch --forward -d "$work/source" -p1 < "$here/espeak-offline-deps.patch"
# Do not install anything. The explicit upstream patch removes a fallback fetch.
# EXTRA_cmn=OFF excludes the optional Unihan/CC-CEDICT extension.
timeout --signal=TERM --kill-after=5s 75s cmake -S "$work/source" -B "$work/build" \
    -DCMAKE_BUILD_TYPE=Release -DCMAKE_C_COMPILER=/usr/bin/gcc -DCMAKE_CXX_COMPILER=/usr/bin/g++ \
    -DBUILD_SHARED_LIBS=OFF -DUSE_MBROLA=OFF -DUSE_LIBSONIC=OFF -DUSE_LIBPCAUDIO=OFF \
    -DESPEAK_COMPAT=OFF -DEXTRA_cmn=OFF -DFETCHCONTENT_FULLY_DISCONNECTED=ON \
    -DCMAKE_EXPORT_NO_PACKAGE_REGISTRY=ON -DCMAKE_FIND_USE_PACKAGE_REGISTRY=OFF
timeout --signal=TERM --kill-after=5s 180s cmake --build "$work/build" --target data --parallel 2
build_data="$work/build/espeak-ng-data"
exe="$work/build/src/espeak-ng"
[ -f "$exe" ] && [ ! -L "$exe" ] && [ -x "$exe" ]
install -m 0700 -- "$exe" "$work/voice/espeak-ng"
for rel in phondata phonindex phontab intonations cmn_dict en_dict lang/sit/cmn lang/gmw/en; do
    [ -f "$build_data/$rel" ] && [ ! -L "$build_data/$rel" ]
    install -D -m 0600 -- "$build_data/$rel" "$work/voice/espeak-ng-data/$rel"
done
for name in COPYING COPYING.APACHE COPYING.BSD2 COPYING.UCD; do
    install -m 0600 -- "$work/source/$name" "$work/voice/licenses/$name"
done
python3 -B "$here/assets/check_mandarin.py" --executable "$work/voice/espeak-ng" --data-parent "$work/voice"
# A private, marked candidate output; no root, apt/pip, global install or driver operations.
mkdir -- "$out"
if ! mv -T -- "$work/voice" "$out/voice"; then
    rmdir -- "$out" || true
    exit 2
fi
printf '%s\n' 'Verified local voice build only; redistribution and native GPU readiness are separate gates.'
