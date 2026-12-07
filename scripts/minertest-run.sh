#!/bin/sh
# Reset the mining scene, start the miner, wait $1 seconds (default 40), print status + miner debug log.
cd "$(dirname "$0")/.."
C(){ curl -s -X POST -H "Content-Type: application/json" -d "{\"line\":\"$1\"}" http://127.0.0.1:8788/api/command >/dev/null; }
sh scripts/minertest-mine-scene.sh >/dev/null 2>&1; sleep 2
C ".set autowalk touch_drag 0.3"
L=$(wc -l < logs/proxy.log)
C ".miner sethome"; C ".miner start force"
sleep "${1:-40}"
C ".miner status"; sleep 1
tail -n +$L logs/proxy.log | grep -E 'miner|DiamondMiner' | grep -v 'yaw servo' | sed -E 's/^time=[^T]*T([0-9:.]*)[^ ]* level=[A-Z]* /\1 /' | cut -c1-330 | awk '!seen[substr($0,14)]++' | tail -${2:-40}
