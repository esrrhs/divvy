#!/bin/bash
# 每天凌晨由 launchd 触发：启动 divvy 本地服务 → 一键签到 → 等全部结束 → 关服务退出。
set -u
ROOT=${ROOT:-$(cd "$(dirname "$0")/.." && pwd)}
PORT=17645
BASE="http://127.0.0.1:$PORT"
LOG="$HOME/Library/Logs/divvy-checkin.log"
PY=/usr/bin/python3
RUNLOG=$(mktemp /tmp/divvy-checkin-server.XXXXXX)
SERVER_PID=""

log() { echo "$(date '+%F %T') $*" >> "$LOG"; }

cleanup() {
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill "$SERVER_PID" 2>/dev/null
    for _ in 1 2 3 4 5; do
      kill -0 "$SERVER_PID" 2>/dev/null || break
      sleep 1
    done
    kill -9 "$SERVER_PID" 2>/dev/null
  fi
  rm -f "$RUNLOG"
}
trap cleanup EXIT

if [ "$(find "$LOG" -size +5M 2>/dev/null)" ]; then
  tail -n 1000 "$LOG" > "$LOG.tmp" && mv "$LOG.tmp" "$LOG"
fi

if curl -s -m 2 "$BASE/api/checkin" >/dev/null 2>&1; then
  log "端口 $PORT 已有服务在跑，跳过本次"
  exit 0
fi

log "==== 自动签到开始 ===="
cd "$ROOT" || { log "进入 $ROOT 失败"; exit 1; }
"$ROOT/bin/divvy" -no-open -port "$PORT" > "$RUNLOG" 2>&1 &
SERVER_PID=$!

TOKEN=""
for _ in $(seq 1 60); do
  TOKEN=$(sed -n 's/.*token=\([A-Za-z0-9_-]*\).*/\1/p' "$RUNLOG" | head -1)
  [ -n "$TOKEN" ] && break
  if ! kill -0 "$SERVER_PID" 2>/dev/null; then
    log "divvy 启动失败：$(tail -n 5 "$RUNLOG")"
    exit 1
  fi
  sleep 1
done
if [ -n "$TOKEN" ]; then
  for _ in $(seq 1 30); do
    curl -s -m 2 "$BASE/api/checkin?token=$TOKEN" >/dev/null 2>&1 && break
    sleep 1
  done
else
  log "拿不到 token，启动日志：$(tail -n 5 "$RUNLOG")"
  exit 1
fi

RESP=$(curl -s -m 10 -X POST "$BASE/api/checkin?token=$TOKEN" -H 'Content-Type: application/json' -d '{"close_running":true}')
if ! echo "$RESP" | "$PY" -c 'import sys,json; d=json.load(sys.stdin); sys.exit(0 if d.get("running") else 1)' 2>/dev/null; then
  log "触发签到失败：$RESP"
  exit 1
fi
log "签到任务已触发：$(echo "$RESP" | "$PY" -c 'import sys,json; print(json.load(sys.stdin)["id"])' 2>/dev/null)"

DEADLINE=$(( $(date +%s) + 2400 ))
while :; do
  SNAP=$(curl -s -m 10 "$BASE/api/checkin?token=$TOKEN")
  DONE=$(echo "$SNAP" | "$PY" -c '
import sys, json
d = json.load(sys.stdin)
if d.get("running"):
    sys.exit(1)
for it in d.get("items", []):
    print("%s: %s %s" % (it["backend"], it["status"], it.get("message", "")))
' 2>/dev/null)
  if [ -n "$DONE" ]; then
    log "签到结果："
    echo "$DONE" | while IFS= read -r line; do log "  $line"; done
    break
  fi
  if [ "$(date +%s)" -ge "$DEADLINE" ]; then
    log "等待超过 40 分钟仍未结束，强制收尾。最后状态：$SNAP"
    break
  fi
  sleep 15
done

log "==== 自动签到结束，关闭服务 ===="
exit 0