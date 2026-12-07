#!/bin/sh
# Give the test player a pickaxe kit (local test world only: clears the inventory).
#   fortune: hotbar 1 netherite Efficiency V, hotbar 2 iron Fortune III
#   iron:    hotbar 1 plain iron pickaxe
#   stone:   hotbar 1 stone pickaxe, hotbar 2 wooden pickaxe
#   eff:     hotbar 1 diamond Efficiency V (the original kit)
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1
A="adb -s 127.0.0.1:16416"; DEV=${DEV:-/dev/input/event9}
key(){ $A shell "sendevent $DEV 1 $1 1; sendevent $DEV 0 0 0; sendevent $DEV 1 $1 0; sendevent $DEV 0 0 0"; sleep 0.4; }
B(){ sh scripts/bdscmd.sh "$@" >/dev/null; sleep 0.5; }
B "clear Player1" "give Player1 cooked_beef 32"
case "$1" in
fortune) B "replaceitem entity Player1 slot.hotbar 0 netherite_pickaxe"; key 2; B "enchant Player1 efficiency 5"
         B "replaceitem entity Player1 slot.hotbar 1 iron_pickaxe"; key 3; B "enchant Player1 fortune 3"; key 2 ;;
iron)    B "replaceitem entity Player1 slot.hotbar 0 iron_pickaxe"; key 2 ;;
stone)   B "replaceitem entity Player1 slot.hotbar 0 stone_pickaxe" "replaceitem entity Player1 slot.hotbar 1 wooden_pickaxe"; key 2 ;;
eff)     B "replaceitem entity Player1 slot.hotbar 0 diamond_pickaxe"; key 2; B "enchant Player1 efficiency 5" ;;
esac
tail -12 bds/console.log | grep -iE "enchant|replac|error" | cut -c27-140
