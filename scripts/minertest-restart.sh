#!/bin/sh
# Rebuild proxy.exe, restart it against the local BDS (config.bds.json), cold-start Minecraft in MuMu
# and tap through "Unknown External Server". Usage: sh scripts/minertest-restart.sh [nobuild]
set -e
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1
A="adb -s 127.0.0.1:16416"
# Graceful stop of this repo's proxy.exe only (saves settings); force-kills after 8s.
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/stop.ps1 >/dev/null
START=$(wc -l < logs/proxy.log)
sleep 1
if [ "$1" != "nobuild" ]; then
  if ! powershell -NoProfile -File build.ps1 -SkipTests > logs/build.log 2>&1; then
    echo "BUILD FAILED:"; tail -20 logs/build.log; exit 1
  fi
  tail -1 logs/build.log
fi
powershell -NoProfile -Command "Start-Process -FilePath .\proxy.exe -ArgumentList @('-config','config.bds.json','-control','127.0.0.1:8788','-launcher','127.0.0.1:8787','-log-file','logs/proxy.log','-log-level','debug') -WorkingDirectory (Get-Location) -WindowStyle Hidden"
sleep 4
$A reverse tcp:19135 tcp:19135 >/dev/null
$A shell 'ps -A | grep -q mumu-rela || (setsid nohup /data/local/tmp/mumu-relay -listen 127.0.0.1:19135 -to 10.0.2.2:19135 >> /data/local/tmp/mumu-relay.log 2>&1 < /dev/null &)'
DISP=$($A shell dumpsys window displays | awk '/mDisplayId=/{d=$2} /mCurrentFocus=.*minecraftpe/{print d; exit}' | sed 's/mDisplayId=//')
DOPT=""; [ -n "$DISP" ] && DOPT="--display $DISP"
$A shell "am force-stop com.mojang.minecraftpe; sleep 1; am start $DOPT -a android.intent.action.VIEW -d 'minecraft://connect/?serverUrl=127.0.0.1&serverPort=19135' com.mojang.minecraftpe" >/dev/null
sleep 22
# After an emulator reboot Minecraft wasn't running: find the display it opened on.
DISP=$($A shell dumpsys window displays | awk '/mDisplayId=/{d=$2} /mCurrentFocus=.*minecraftpe/{print d; exit}' | sed 's/mDisplayId=//')
[ -z "$DISP" ] && DISP=0
$A shell input -d $DISP tap 957 597
for i in $(seq 1 30); do
  sleep 2
  # The trust dialog can appear late; re-tap Continue until the proxy sees a connection.
  if [ $((i % 4)) -eq 0 ] && ! tail -n +$((START+1)) logs/proxy.log | grep -q 'msg="client connected\|msg=spawned'; then
    $A shell input -d $DISP tap 957 597
  fi
  if tail -n +$((START+1)) logs/proxy.log | grep -q 'msg=spawned'; then sleep 3; echo "spawned (display $DISP)"; exit 0; fi
done
echo "did not spawn"; exit 1
