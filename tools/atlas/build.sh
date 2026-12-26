#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/../.."
: "${H:?}"
mkdir -p "$H"
r1=${R1_ROOT:-$PWD}
if ! test -d "$r1/firmware/esp32-s3";then r1="$PWD/../Nookonaut";fi
fw="$r1/firmware/esp32-s3"
if ! test -f "$fw/deps/cJSON/cJSON.c";then (cd "$fw" && python3 fetch.py);fi
gcc -O2 -fPIC -c "$fw/deps/cJSON/cJSON.c" -o "$H/json.o"
g++ -std=c++17 -O2 -Wall -Wextra -Werror -shared -fPIC -I "$fw/main" -I "$fw/deps/cJSON" "$fw/main/control.cpp" "$fw/main/codec.cpp" tools/atlas/interface.cpp "$H/json.o" -o "$H/r1.so"
swiftc -D ATLAS -module-cache-path "$H/swift" apps/ios/Nook/Core/*.swift tools/looplab/main.swift -o "$H/phone"
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "$H/atlasd" .)
