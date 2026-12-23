#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
mkdir -p out
gcc -c -O1 -fsanitize=undefined -fno-sanitize-recover=all deps/cJSON/cJSON.c -o out/cJSON.o
g++ -std=c++17 -Wall -Wextra -Werror -O1 -g -fsanitize=undefined -fno-sanitize-recover=all -I main -I deps/cJSON main/control.cpp main/codec.cpp tests/bridge.cpp out/cJSON.o -lz -o out/bridge
export NOOK_R1_BRIDGE="$PWD/out/bridge"
cd ../../apps/backend
go test -count=1 -race ./cmd/nookbench
