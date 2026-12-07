#!/bin/sh
# Live keyboard movement test: hold each of W A S D for $1 s (default 0.6) and print the displacement.
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1
A="adb -s 127.0.0.1:16416"; DEV=${DEV:-/dev/input/event9}; T=${1:-0.6}
pos(){ sh scripts/bdscmd.sh "querytarget Player1" >/dev/null; sleep 0.7; tail -12 bds/console.log | tr -d '\r\n ' | grep -o '"x":[-0-9.e]*,"y":[-0-9.e]*,"z":[-0-9.e]*' | tail -1; }
sh scripts/bdscmd.sh "tp Player1 200.5 -58 200.5 0 0" >/dev/null; sleep 1.5
for k in W:17 A:30 S:31 D:32; do
  b=$(pos)
  $A shell "sendevent $DEV 1 ${k#*:} 1; sendevent $DEV 0 0 0; sleep $T; sendevent $DEV 1 ${k#*:} 0; sendevent $DEV 0 0 0"
  sleep 0.8; echo "${k%%:*}: $b -> $(pos)"
done
