#!/usr/bin/env bash
# Sourced from the repository root by both host-side simulation builds.
# Extract only the pinned firmware, without checking out or merging its PR.
set -euo pipefail
cache=$1
rev=392158cb8d5e35f084ddec5975dd8a8738d04895
if [[ -n "${R1_ROOT:-}" || -d firmware/esp32-s3 ]]; then
    fw="${R1_ROOT:-$PWD}/firmware/esp32-s3"
else
    if ! git cat-file -e "$rev^{commit}" 2>/dev/null; then
        git fetch --no-tags origin "$rev"
    fi
    mkdir -p "$cache/r1-$rev"
    git archive "$rev" firmware/esp32-s3/main | tar -xf - -C "$cache/r1-$rev"
    fw="$cache/r1-$rev/firmware/esp32-s3"
fi
test -f "$fw/main/control.cpp"
json_rev=c859b25da02955fef659d658b8f324b5cde87be3
json="$fw/deps/cJSON"
if [[ ! -f "$json/cJSON.c" ]]; then
    json="$cache/cJSON-$json_rev"
    if [[ ! -d "$json/.git" ]]; then git init -q "$json"; fi
    if ! git -C "$json" cat-file -e "$json_rev^{commit}" 2>/dev/null; then
        git -C "$json" fetch --depth=1 --no-tags https://github.com/DaveGamble/cJSON.git "$json_rev"
    fi
    git -C "$json" checkout -q --detach "$json_rev"
    test -z "$(git -C "$json" status --porcelain)"
fi
