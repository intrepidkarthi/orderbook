#!/usr/bin/env bash
# Long orderbook runs on a Mac (Apple silicon) or Linux, WSL2 included.
#
#   bash run-long.sh engine 8      the bare engine: 4 h at GOGC=100, then 4 h at 800
#   bash run-long.sh soak 24       the gateway on 127.0.0.1: three books, 1,000 msg/s
#
# Run one at a time: they would slow each other down. Results go to ./results.
set -euo pipefail
cd "$(dirname "$0")"
test=${1:-engine} hours=${2:-8}
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) bin=bin/mac-arm64 ;;
  Linux-x86_64) bin=bin/linux-amd64 ;;
  *) echo "no build here for $(uname -s) $(uname -m)" >&2; exit 1 ;;
esac
chmod +x "$bin"/* 2>/dev/null || true
if [ "$(uname -s)" = Darwin ]; then caffeinate -ims -w $$ & fi # keep the Mac awake
secs() { awk -v h="$1" 'BEGIN { s = int(h * 3600 + .5); print (s < 1 ? 1 : s) }'; }
total=$(secs "$hours")
out="$PWD/results/$test-$(date +%Y%m%d-%H%M%S)"
mkdir -p "$out"
{ uname -a; echo "started $(date), test $test, hours $hours"
  cat /sys/kernel/mm/transparent_hugepage/enabled 2>/dev/null || true
  sysctl -n machdep.cpu.brand_string 2>/dev/null || grep -m1 'model name' /proc/cpuinfo || true; } | tee "$out/machine.txt"

case $test in
engine)
  each=$((total / 2)) every=$((total / 8 < 600 ? total / 8 : 600))
  for g in 100 800; do
    echo; echo "GOGC=$g for ${each}s"
    GOGC=$g "$bin/obsustain" -duration "${each}s" -interval "${every}s" | tee "$out/engine-gogc$g.txt"
  done ;;
soak)
  # The log stays on the Linux or Mac disk: under WSL a Windows folder is a network
  # share, slow and with its own idea of what a sync means.
  venue=$(mktemp -d "${HOME}/orderbook-soak.XXXXXX") books=BTC-USD,ETH-USD,SOL-USD
  free=$(df -Pk "$venue" | awk 'NR == 2 { print int($4 / 1048576) }')
  [ "$free" -ge 10 ] || { echo "only $free GB free; the log needs 10" >&2; exit 1; }
  "$bin/obgw" -addr 127.0.0.1:9000 -admin 127.0.0.1:9100 -symbols "$books" -datadir "$venue" \
    -checkpoint 60s -wal-retain 1073741824 -rate 1e9 -burst 1e9 \
    -accounts "$("$bin/obsoak" -conns 8 -users 4 -print-accounts)" > "$out/gateway.log" 2>&1 &
  gw=$!
  trap 'kill $gw 2>/dev/null || true; wait $gw 2>/dev/null || true; rm -rf "$venue"' EXIT
  up=0
  for _ in $(seq 30); do
    sleep 1
    kill -0 $gw 2>/dev/null || break
    if curl -sf -m 2 http://127.0.0.1:9100/healthz > /dev/null; then up=1; break; fi
  done
  [ $up = 1 ] || { tail -20 "$out/gateway.log"; echo "the gateway did not start" >&2; exit 1; }
  warm=$((total / 5 < 60 ? total / 5 : 60)) sample=$((total / 20 < 60 ? total / 20 : 60))
  rc=0
  "$bin/obsoak" -addr 127.0.0.1:9000 -admin 127.0.0.1:9100 -symbols "$books" -conns 8 -users 4 \
    -rate 1000 -duration "${total}s" -warmup "${warm}s" -sample "$((sample < 1 ? 1 : sample))s" 2>&1 | tee "$out/soak.txt" || rc=$?
  alive=no; kill -0 $gw 2>/dev/null && alive=yes
  echo "obsoak exit $rc, gateway still up: $alive, log on disk: $(du -sh "$venue" | cut -f1)" | tee "$out/after.txt" ;;
*) echo "test is engine or soak" >&2; exit 1 ;;
esac
echo; echo "Done. Results: $out"
