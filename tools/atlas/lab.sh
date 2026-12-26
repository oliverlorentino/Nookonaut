#!/usr/bin/env bash
# Prepare a private DB or run a single episode. Use with an activated Python venv.
set -euo pipefail
umask 077
cd "$(dirname "$0")"
export LAB="${LAB:-$HOME/.nook-atlas}"
export H="${H:-$LAB/atlas}"
export MUJOCO_GL="${MUJOCO_GL:-egl}"
export MESA_SHADER_CACHE_DIR="${MESA_SHADER_CACHE_DIR:-$H}"
export OPENBLAS_NUM_THREADS=1
export LP_NUM_THREADS="${LP_NUM_THREADS:-2}"
mkdir -p "$LAB/run" "$H"
if command -v pg_config >/dev/null;then export PATH="$(pg_config --bindir):$PATH";fi
case "${1:-help}" in
  build) bash build.sh ;;
  test) python -m unittest -v ;;
  agency) python check_agency.py ;;
  start)
    if ! test -f "$LAB/db/PG_VERSION";then
      initdb -D "$LAB/db" -U postgres --no-locale -E UTF8 --auth-local=trust --auth-host=reject
    fi
    if ! pg_ctl -D "$LAB/db" status >/dev/null;then
      env -u DEEPSEEK_API_KEY -u OPENAI_API_KEY pg_ctl -D "$LAB/db" -o "-k $LAB/run -c listen_addresses='' -c unix_socket_permissions=0700" -l "$LAB/postgres.log" -w start
    fi ;;
  stop) pg_ctl -D "$LAB/db" -m fast -w stop ;;
  run) : "${DEEPSEEK_API_KEY:?set a key for live model calls}"; python run.py "${2:?new episode name}" ;;
  movie) python render.py "${2:?episode name}" movie ;;
  export)
    shift
    if ! test -s "$H/package/build/three.min.js";then
      curl -fsSL https://registry.npmjs.org/three/-/three-0.160.0.tgz | tar -xz -C "$H" package/build/three.min.js package/LICENSE
    fi
    test "$#" -ge 1; python export.py "$@" ;;
  *) echo 'bash lab.sh build | test | agency | start | run NAME | movie NAME | export NAME ... | stop' ;;
esac
