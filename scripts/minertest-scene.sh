#!/bin/sh
# Reset the probe tunnel: deepslate block 190..215, corridor x=200 z=200..202 (feet+head), player at its start facing +Z.
cd "$(dirname "$0")/.."
sh scripts/bdscmd.sh "fill 190 -62 190 215 -52 215 deepslate" "fill 200 -58 200 200 -57 202 air" "tp Player1 200.5 -58 200.5 0 0" "gamemode survival Player1" "effect Player1 instant_health 1 10 true" "kill @e[type=item]"
