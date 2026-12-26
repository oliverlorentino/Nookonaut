#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/../.."
: "${H:?}"
mkdir -p "$H"
source tools/r1-source.sh "$H"
gcc -O2 -fPIC -c "$json/cJSON.c" -o "$H/json.o"
g++ -std=c++17 -O2 -Wall -Wextra -Werror -shared -fPIC -I "$fw/main" -I "$json" "$fw/main/control.cpp" "$fw/main/codec.cpp" tools/atlas/interface.cpp "$H/json.o" -o "$H/r1.so"
swiftc -D ATLAS -module-cache-path "$H/swift" apps/ios/Nook/Core/*.swift tools/looplab/main.swift -o "$H/phone"
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "$H/atlasd" .)
