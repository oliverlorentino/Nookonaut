#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")/../.."
: "${LAB:?}"
mkdir -p "$LAB/bin"
source tools/r1-source.sh "$LAB"
gcc -O2 -c "$json/cJSON.c" -o "$LAB/cJSON.o"
g++ -std=c++17 -O2 -Wall -Wextra -Werror -I "$fw/main" -I "$json" "$fw/main/control.cpp" "$fw/main/codec.cpp" tools/looplab/wheels.cpp "$LAB/cJSON.o" -o "$LAB/bin/wheels"
swiftc -module-cache-path "$LAB/swift" apps/ios/Nook/Core/*.swift tools/looplab/main.swift -o "$LAB/bin/phone"
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -tags looplab -trimpath -o "$LAB/bin/labd" .)
(cd apps/backend && CGO_ENABLED=0 go build -buildvcs=false -trimpath -o "$LAB/bin/nookd" .)
