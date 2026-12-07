#!/bin/sh
# Mining scene: solid deepslate 190..215 (y -62..-52), 1x2 start pocket at x=200 z=200, player facing +Z.
# Diamonds: ahead (200,-58,208), side-wall (203,-57,205), behind a gravel-capped cell (196,-58,206),
# one sealed next to lava (206,-58,212) that must never be dug, one far (194,-58,214).
cd "$(dirname "$0")/.."
sh scripts/bdscmd.sh \
 "fill 190 -62 190 215 -52 215 deepslate" \
 "fill 200 -58 200 200 -57 200 air" \
 "setblock 200 -58 208 deepslate_diamond_ore" \
 "setblock 203 -57 205 deepslate_diamond_ore" \
 "setblock 196 -58 206 deepslate_diamond_ore" \
 "setblock 197 -56 206 gravel" "setblock 197 -56 205 gravel" "setblock 198 -56 206 gravel" \
 "setblock 206 -58 212 deepslate_diamond_ore" "setblock 207 -58 212 lava" \
 "setblock 194 -58 214 deepslate_diamond_ore" \
 "clear Player1 diamond" \
 "tp Player1 200.5 -58 200.5 0 0" "gamemode survival Player1" \
 "effect Player1 instant_health 1 10 true" "kill @e[type=item]"
