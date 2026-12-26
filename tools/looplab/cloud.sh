#!/usr/bin/env bash
# A private, dedicated instance. No LAN listeners, hardware or public ingress.
set -eu
umask 077
: "${LAB:?Set LAB to an absolute private directory}"
cd "$(dirname "$0")/../.."
mkdir -p "$LAB"/{bin,run}
chmod 700 "$LAB" "$LAB/run"
export PATH="$LAB/pg/bin:$PATH"
export NOOK_DATABASE_URL="host=$LAB/run user=postgres dbname=postgres sslmode=disable"
export NOOK_HOME_ID=lab-live NOOK_DATA_DIR="$LAB/live" NOOK_ADDR=127.0.0.1:18741
export NOOK_MODEL_URL=https://api.deepseek.com/chat/completions NOOK_MODEL_NAME=deepseek-flash
export NOOK_MODEL_MODE=cloud NOOK_MODEL_USE_ENV_PROXY=1
case "${1:-}" in
start)
  : "${DEEPSEEK_API_KEY:?set DEEPSEEK_API_KEY for live tests}"
  if ! test -f "$LAB/db/PG_VERSION"; then
    env -u DEEPSEEK_API_KEY -u OPENAI_API_KEY initdb -D "$LAB/db" -U postgres --no-locale -E UTF8 --auth-local=trust --auth-host=reject > "$LAB/init.log"
  fi
  if ! pg_ctl -D "$LAB/db" status >/dev/null;then
    env -u DEEPSEEK_API_KEY -u OPENAI_API_KEY pg_ctl -D "$LAB/db" -o "-k $LAB/run -c listen_addresses='' -c unix_socket_permissions=0700" -l "$LAB/postgres.log" -w start
  fi
  if test -s "$LAB/live.pid" && [ "$(ps -o args= -p "$(cat "$LAB/live.pid")")" = "$LAB/bin/nookd" ];then echo "already running"; exit 1;fi
  export NOOK_MODEL_KEY="$DEEPSEEK_API_KEY"
  export NOOK_DEEPSEEK_FAST=1
  unset DEEPSEEK_API_KEY OPENAI_API_KEY
  nohup "$LAB/bin/nookd" >>"$LAB/backend.log" 2>&1 </dev/null &
  pid=$!
  echo "$pid" > "$LAB/live.pid"
  sleep .4
  kill -0 "$pid"
  "$LAB/bin/nookd" health
  ;;
status)
  pg_ctl -D "$LAB/db" status
  "$LAB/bin/nookd" health
  curl -fsS "http://$NOOK_ADDR/healthz"
  ;;
stop)
  if test -s "$LAB/live.pid";then
    pid=$(cat "$LAB/live.pid")
    if [ "$(ps -o args= -p "$pid")" = "$LAB/bin/nookd" ]; then
      kill -TERM "$pid"
      sleep 1
    fi
  fi
  pg_ctl -D "$LAB/db" -m fast -w stop
  ;;
*) echo "usage: bash tools/looplab/cloud.sh start|status|stop"; exit 2 ;;
esac
