#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/../.."
: "${LAB:?}"
mkdir -p "$LAB/bin"
r1=${R1_ROOT:-$PWD}
if ! test -d "$r1/firmware/esp32-s3";then r1="$PWD/../Nookonaut";fi
fw="$r1/firmware/esp32-s3"
if ! test -f "$fw/deps/cJSON/cJSON.c";then (cd "$fw" && python3 fetch.py); fi
gcc -O2 -c "$fw/deps/cJSON/cJSON.c" -o "$LAB/cJSON.o"
g++ -std=c++17 -O2 -Wall -Wextra -Werror -I "$fw/main" -I "$fw/deps/cJSON" "$fw/main/control.cpp" "$fw/main/codec.cpp" tools/looplab/wheels.cpp "$LAB/cJSON.o" -o "$LAB/bin/wheels"
swiftc -module-cache-path "$LAB/swift" apps/ios/Nook/Core/*.swift tools/looplab/main.swift -o "$LAB/bin/phone"
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -tags looplab -trimpath -o "$LAB/bin/labd" .)
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "$LAB/bin/nookd" .)
