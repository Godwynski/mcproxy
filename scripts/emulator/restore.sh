#!/bin/sh
# Undo the 2026-11-23 MuMu debloat. Run: sh scripts/emulator/restore.sh
A="adb -s 127.0.0.1:16416"
$A shell cmd package install-existing com.mumu.store
$A shell cmd package install-existing com.netease.mumu.cloner
$A shell cmd package install-existing com.nemu.oaidmanager
$A shell cmd package install-existing com.google.android.play.games
$A shell cmd package install-existing com.android.camera2
$A shell cmd package install-existing com.android.gallery3d
$A shell cmd package install-existing com.google.android.contacts
$A shell cmd package install-existing com.google.android.syncadapters.contacts
$A shell cmd package install-existing com.google.android.syncadapters.calendar
$A shell cmd package install-existing com.android.htmlviewer
$A shell cmd package install-existing com.android.hotspot2.osulogin
$A shell cmd package install-existing com.android.soundpicker
$A shell cmd package install-existing com.android.settings.intelligence
$A shell cmd package install-existing com.android.wallpaper
$A shell cmd package install-existing com.android.wallpapercropper
$A shell cmd package install-existing com.android.providers.downloads.ui
$A shell cmd package install-existing com.android.adservices.api
$A shell cmd package install-existing com.android.federatedcompute.services
$A shell cmd package install-existing com.android.ondevicepersonalization.services
$A shell settings put global wifi_scan_always_enabled 0
$A shell settings delete global ble_scan_always_enabled
$A shell settings put global window_animation_scale 0.5
$A shell settings put global transition_animation_scale 0.5
$A shell settings put global animator_duration_scale 0.5
$A shell settings put global package_verifier_user_consent 1
$A shell settings delete global verifier_verify_adb_installs
$A shell settings delete global package_verifier_enable
$A shell cmd location set-location-enabled true
