#!/bin/sh
# Live packet-movement test: open room on the mining scene, run .nudge/.goto moves, print the server's
# position after each and the puppet corrections from the proxy log. Usage: sh scripts/packettest.sh
cd "$(dirname "$0")/.."
C(){ curl -s -X POST -H "Content-Type: application/json" -d "{\"line\":\"$1\"}" http://127.0.0.1:8788/api/command >/dev/null; }
pos(){ sh scripts/bdscmd.sh "querytarget Player1" >/dev/null; sleep 0.7; tail -12 bds/console.log | tr -d '\r\n ' | grep -o '"x":[-0-9.e]*,"y":[-0-9.e]*,"z":[-0-9.e]*' | tail -1; }
sh scripts/minertest-mine-scene.sh >/dev/null 2>&1
sh scripts/bdscmd.sh "fill 192 -58 192 213 -55 213 air" "setblock 204 -58 200 deepslate" "setblock 205 -58 200 deepslate" "fill 206 -58 198 206 -57 202 deepslate" >/dev/null
sleep 2
L=$(wc -l < logs/proxy.log)
IFS='|'; for m in ${MOVES:-.nudge east 4|.nudge south 3|.nudge west 4|.nudge north 3|.goto 208 -58 200|.goto 200 -58 200}; do
  C "$m"; sleep ${WAIT:-4}; echo "$m -> $(pos)"
done
echo "corrections: $(tail -n +$L logs/proxy.log | grep -c 'puppet corrected')"
tail -n +$L logs/proxy.log | grep -E 'PacketMove|puppet (corrected|engage|release)|hack say' | sed -E 's/^time=[^T]*T([0-9:.]*)[^ ]* level=[A-Z]* /\1 /' | cut -c1-200 | tail -${LINES:-30}
