#!/usr/bin/env bash
set -eu
cd "$(dirname "$0")"
mkdir -p out
g++ -std=c++17 -Wall -Wextra -Werror -O1 -g -fsanitize=undefined -fno-sanitize-recover=all -I main main/control.cpp tests/control_test.cpp -o out/control_test
out/control_test
