# Playing Android (Google Play) Minecraft Bedrock on a Windows 11 PC, without MuMu

Researched 2026-12-08. Machine: Windows 11 Pro 10.0.26300, AMD Radeon RX 580 2048SP (driver 31.0.21925.1001), WSL not installed, Parsec + MuMu virtual display adapters present.
Every claim has a URL. Anything not confirmed from a primary source is marked **UNVERIFIED**.
Scope: only routes that use the legitimately purchased Android copy. Nothing here bypasses licensing.

## TL;DR

- **Top pick (conditional): minecraft-linux `mcpelauncher` inside WSL2 + WSLg** (Flatpak or distro package). It runs the real Android Bedrock APK natively on Linux, with no Android emulator. It needs only your Google Play ownership. On this PC the AMD driver supports WSLg vGPU. **Big caveat:** it is a Linux/macOS project, and there is no Windows or WSL support. The maintainer's tracker shows the project struggling with the newest versions, including 1.26.40 and 1.26.60 crash reports. Your proxy targets **1.26.66**, which may not run at all. Test before committing.
- **Runner-up (most reliable, not an emulator): scrcpy streaming from your Android phone.** The phone runs the game and your Realm sign-in as normal. You see and control it on the PC. Latency is the cost, and the PC adds no GPU load. It will work with 1.26.66, because the phone is the real client.
- **Not viable or not recommended:** WSA (dead), Google Play Games on PC (no evidence Minecraft Bedrock is listed, and it is a VM-based emulator anyway). The Android purchase does not unlock the Windows edition.
- If you want a real fix for the "get off MuMu" goal, a Linux dual-boot (not WSL) removes the GPU-passthrough doubt. It is the same launcher, so it has the same version-currency risk.

## Comparison

| Option | Emulator? | Realms works? | Version currency vs 1.26.x | Performance | Setup effort | Risk |
|---|---|---|---|---|---|---|
| mcpelauncher in WSL2/WSLg | No (native Linux ELF + Android compat layer; WSL2 itself is a lightweight VM) | Xbox login supported except 1.13.0-1.16.1X; Realms not documented: **UNVERIFIED** | Docs list only up to ~1.21.x; issues show 1.26.33 OK, 1.26.40 and 1.26.60 broken for some users; 1.26.66 **UNVERIFIED** | Maintainer's issue calls WSL2 GPU support "limited"; needs GLES 3.0+ via Mesa d3d12 | Medium | High (unofficial, version breakage, Windows not a target) |
| mcpelauncher on Linux dual-boot/VM | No | same as above | same as above | Best of the mcpelauncher routes (native GPU) | High (reboot to play) | Medium-high |
| scrcpy from phone | No (phone is the client) | Yes, it is the normal Android app | Always current | 35-70 ms project latency goal; game runs on phone | Low | Low (phone heat/battery; input feel) |
| WSA (community builds) | Yes (Hyper-V VM) | UNVERIFIED | Android 13 base; modern Play/integrity checks **UNVERIFIED** | Okay when it worked | High | High (unsupported since 2025-03-05) |
| Google Play Games on PC | Yes (VM, needs hardware virtualization) | n/a: no Minecraft Bedrock listing found | n/a | n/a | Low | Not available |
| Bliss OS / Android-x86 VM, Waydroid | Yes | UNVERIFIED | UNVERIFIED | Worse than MuMu typically | High | High |
| Buy Windows edition | No | Yes (official) | Always current | Best | Trivial | Costs money; Android purchase does not transfer |

## Option findings

### 1. mcpelauncher (minecraft-linux)

- It is "an unstable unofficial launcher for the Android version of Minecraft: Bedrock Edition on linux and macOS". Windows is not mentioned. https://github.com/minecraft-linux/mcpelauncher-manifest
- The UI repo is also described as Linux and macOS only. https://github.com/minecraft-linux/mcpelauncher-ui-manifest
- Ownership: "the Google Play account you sign in with needs to own the game on the Play Store". It cannot download from the Amazon, Apple or Microsoft stores, and APK files are not supported. https://minecraft-linux.github.io/faq/
- Install options: AppImage (marked deprecated), Flatpak (`io.mrarm.mcpelauncher`, flathub-beta per the README), Debian/Ubuntu/Fedora packages, AUR. https://github.com/minecraft-linux/mcpelauncher-manifest and https://minecraft-linux.github.io/
- Versions: the README lists, for example, Linux x86_64 with GLES 3.0 as 1.13.0 to 1.21.73. The site says Google Play lets you download "the latest version and even a few previous versions". 1.20.30+ needs OpenGL ES 3.0 for hardware rendering. https://github.com/minecraft-linux/mcpelauncher-manifest and https://minecraft-linux.github.io/faq/
- These docs lag reality. Issues show:
  - #1954 (Aug 2026): 1.26.33 works, 1.26.40.5 freezes or segfaults on Flatpak and native Arch. The maintainer says he no longer uses Linux x86_64 daily. He suggests downgrading to 1.21.100 and doubts the Android compatibility layer long-term because of PairipCore. https://github.com/minecraft-linux/mcpelauncher-manifest/issues/1954
  - #2126 (Oct 2026): the 1.26.60.4 update broke launching on SteamOS/Flatpak ("Failed to load libpairipcore", signal 11). The only workaround is rolling back. https://github.com/minecraft-linux/mcpelauncher-manifest/issues/2126
  - 1.26.66 (your proxy's version): **UNVERIFIED**. No source found either way.
- Xbox/Realms: the README says Xbox login fails on 1.13.0-1.16.1X, you cannot receive Xbox Live invites on any version, and joining launcher-hosted worlds via Xbox friends may fail. Realms is not mentioned. https://github.com/minecraft-linux/mcpelauncher-manifest. Whether Realms joins work: **UNVERIFIED**. Expect Microsoft sign-in to work, since it is the same Android client.
- Windows port: the feature request #1777 is open. The maintainer (Apr 2026) said a Windows version "costs more time and money than buying the Windows Edition would". The issue author rejected WSL2 for "limited GPU support and performance issues". https://github.com/minecraft-linux/mcpelauncher-manifest/issues/1777
- WSL2/WSLg: Microsoft documents GUI apps with a vendor vGPU driver for Intel, AMD or NVIDIA, giving hardware-accelerated OpenGL. https://learn.microsoft.com/en-us/windows/wsl/tutorials/gui-apps. That mcpelauncher actually runs well on WSLg: **UNVERIFIED**. I found no report.
- GPU note: an RX 580 (Polaris) should work via the Mesa d3d12 (Gallium "D3D12") driver in WSL. Whether it exposes OpenGL ES 3.0 is **UNVERIFIED** on this card and driver. Check with `glxinfo -B`, and see Step 4 below.
- Proxy note: it will connect to a custom server IP. Joining a proxy is a LAN/direct-IP feature of the game. The WSL2 network needs mirrored mode or the proxy bound reachable from WSL (see guide).

### 2. Windows Subsystem for Android (WSA)

- Microsoft ended support on March 5, 2025 for WSA, the Amazon Appstore on Windows, and dependent apps. A Microsoft support answer says an existing install should keep working but gets no updates. https://learn.microsoft.com/en-us/answers/a/8045691 and https://www.theregister.com/2024/03/05/windows_subsystem_android/
- One user reported WSA vanished after the March 5 update. https://learn.microsoft.com/en-us/answers/a/8242510
- Community builds (MagiskOnWSA/WSABuilds) on Windows build 26300, and Minecraft + Realms on them: **UNVERIFIED**. I did not check those repos. It is also a Hyper-V Android VM, so it is an emulator in practice, and unsupported.

### 3. Google Play Games on PC

- It requires hardware virtualization, Windows 10 v2004+, SSD, 8 GB RAM. https://support.google.com/googleplay/answer/11358071
- It is a VM-based environment and it only runs titles Google lists. I found no evidence Minecraft Bedrock is offered. https://developer.android.com/games/playgames. Not confirmed on the Play listing: **UNVERIFIED**. Purchase carryover: n/a.

### 4. Cross-buy / licensing

- Official Microsoft community answers say an Android purchase is tied to the Google account, not the Microsoft account, and the phone and Windows editions are separate purchases. These are community/Microsoft Q&A posts, not an official policy page. https://learn.microsoft.com/en-us/answers/a/8080102. A related Mojang bug request asks for other-store purchases to show on the profile and is not a fix. https://bugs.mojang.com/browse/MCL-21740
- Official Mojang help page confirming "no cross-buy" was not located: **UNVERIFIED** as primary-source. Check https://help.minecraft.net.
- Realms Plus works on any Bedrock platform: **UNVERIFIED** here, since I did not fetch a Mojang page. See https://help.minecraft.net and https://www.minecraft.net/realms.

### 5. Lighter alternatives

- **scrcpy:** supports Windows, needs USB debugging, Android 5.0+. Project cites 35-70 ms latency as a goal. It supports physical-keyboard/mouse simulation (`--keyboard=uhid`, `--otg`). https://github.com/Genymobile/scrcpy
  - Games typically need touch gestures. Mapping WASD/mouse-look to touch is not provided by scrcpy itself. Mouse-look feel in Minecraft over scrcpy: **UNVERIFIED**.
  - Best use: play with touch on PC screen, or use `--otg` with a keyboard/mouse if the Android game accepts them. Bedrock on Android does support external keyboard/mouse natively (**UNVERIFIED** source).
- **Waydroid, Bliss OS / Android-x86 VM:** not checked against primary sources. These are emulator-class and Linux-oriented. **UNVERIFIED**, not recommended.
- **Linux dual-boot:** same mcpelauncher, avoids WSL GPU limits. Native Linux x86_64 Flatpak is the most exercised target, but the issues above show new versions break there too.

### 6. Legality / ToS

- mcpelauncher requires you to own the game on Google Play. The site also advises against buying the Android version just for this launcher. https://minecraft-linux.github.io/
- The project is unofficial. Using it against Mojang's EULA or Google's terms: **UNVERIFIED** (not reviewed). Read https://www.minecraft.net/en-us/eula and https://www.minecraft.net/en-us/usage-guidelines. Do not use cracked APKs, which is out of scope here.
- Account risk of running modified clients plus a MITM proxy on a Realm is yours to weigh. Realms terms: **UNVERIFIED**.

## Ranking

1. **Test mcpelauncher in WSL2 (30 to 60 minutes of effort).** If it launches 1.26.66 and joins your Realm, you are done.
2. If it fails, **scrcpy** is the dependable fallback.
3. If you want zero compromise on performance, buying the Windows edition is the only official route. This is not recommended unless the above fail.

## Setup guide: mcpelauncher on this PC (Win 11, RX 580)

Nothing below has been run on this machine. The commands are from the cited docs and common practice.

1. **Update the AMD driver** to a current Adrenalin release. Microsoft says WSL GUI needs the vendor driver. https://learn.microsoft.com/en-us/windows/wsl/tutorials/gui-apps. Note: AMD moved Polaris to maintenance mode. A WSL-compatible driver on RX 580: **UNVERIFIED**.
2. **Install WSL** (admin PowerShell), then reboot:
   ```powershell
   wsl --install -d Ubuntu
   wsl --update
   wsl --shutdown
   ```
   Source: https://learn.microsoft.com/en-us/windows/wsl/tutorials/gui-apps
3. **Check GPU in Ubuntu:**
   ```bash
   sudo apt update && sudo apt install -y mesa-utils
   glxinfo -B   # want "D3D12 (AMD Radeon RX 580...)" and OpenGL ES 3.x
   ```
   If it shows llvmpipe (software), games will crawl. Stop here and go dual-boot or scrcpy.
4. **Install the launcher.** Preferred is the distro package or Flatpak per https://minecraft-linux.github.io/ . Flatpak example (needs `flatpak` and `--user` repos, systemd enabled in WSL: add `[boot]\nsystemd=true` to `/etc/wsl.conf`, then `wsl --shutdown`):
   ```bash
   sudo apt install -y flatpak
   flatpak remote-add --if-not-exists flathub-beta https://flathub.org/beta-repo/flathub-beta.flatpakrepo
   flatpak install flathub-beta io.mrarm.mcpelauncher
   flatpak run io.mrarm.mcpelauncher
   ```
   The beta remote name is from the README; exact URL **UNVERIFIED**.
5. **Sign in with Google** (the account that bought Minecraft), then download. Given the version issues above, **pick an older working profile first** (for example 1.26.33 or 1.21.100) to confirm the setup works, then try 1.26.66. https://github.com/minecraft-linux/mcpelauncher-manifest/issues/1954
6. **Xbox sign-in:** use the in-game Microsoft/Xbox sign-in. Then try Realms. If Realms invites fail, that is a known Xbox Live limitation class (see README).
7. **Proxy:** add your proxy address as an external server (direct connect). For WSL to reach the Windows proxy, enable mirrored networking in `%UserProfile%\.wslconfig` (`[wsl2]` / `networkingMode=mirrored`), then `wsl --shutdown`. This setting is from Microsoft's WSL docs: https://learn.microsoft.com/en-us/windows/wsl/networking (not fetched; **UNVERIFIED**).

## Open questions / unverified

- Does 1.26.66 launch on mcpelauncher at all?
- Does Realms work end to end there?
- Does the RX 580 expose GLES 3.0+ in WSLg?
- Is Minecraft Bedrock in Google Play Games on PC? (No evidence found.)
- Community WSA builds on build 26300.
- Official Mojang page on no cross-buy and Realms across platforms.
- EULA/ToS review of the launcher and proxy use.
- Whether the user has an Android phone and its model, for the scrcpy route.

## Questions for the user

- Do you have a spare Android phone with Minecraft installed, and a USB cable?
- Are you willing to try a downgraded version, or must it be exactly 1.26.66 for the proxy?
- OK with dual-boot Linux if WSL GPU fails?

---

## Chosen route (2026-12-08): WSABuilds LTS 8 with Google Play

Decision: community Windows Subsystem for Android ([MustardChef/WSABuilds](https://github.com/MustardChef/WSABuilds), release `Windows_11_2407.40000.4.0_LTS_8`, Sept 2026, fixes the 1 Sept 2026 app-crash issue). It installs the real Play Store version of Minecraft and opens it in its own window, with no emulator front end. Runs x86_64 natively on the i5-12400F and renders on the RX 580.

Done so far:
- `VirtualMachinePlatform` enabled (dism exit 3010, **reboot pending**).
- Build `WSA_2407.40000.4.0_x64_Release-Nightly-GApps-13.0-NoAmazon` extracted to `D:\WSA` (this folder IS the install, don't move or delete it). Archive kept at `D:\WSA-download\wsa.7z` and can be deleted once WSA works.

- WSA registered (2026-12-08): `MicrosoftCorporationII.WindowsSubsystemForAndroid 2407.40000.4.0`, InstallLocation `D:\WSA`, Developer Mode on. A pre-reboot launch did not boot the VM (WsaService stopped, crash uploader spawned), as expected with the reboot still pending.

After reboot:
1. Open "Play Store" from the Start menu (or "Windows Subsystem for Android" settings first). Only if it's missing, re-run `D:\WSA\Run.bat`.
2. Sign in to Google in the Play Store, install **Minecraft** (your purchase shows as owned).
3. In Minecraft, sign in to the Microsoft account and open the Realm. For mcproxy, add a server with the PC's LAN IP and the proxy port.
4. Compare smoothness against MuMu in the same spot on the Realm (e.g., Xbox Game Bar's FPS counter, Win+G).

Troubleshooting:
- If WSA won't start on this Insider build (26300), check "WSA Settings → Advanced → Developer mode / Advanced networking". To roll back, uninstall "Windows Subsystem for Android" from Apps, delete `D:\WSA`, and optionally `dism /online /disable-feature /featurename:VirtualMachinePlatform`.
- If MuMu gets slower with Hyper-V on, MuMu 12 has a Hyper-V compatible mode. Or disable VirtualMachinePlatform when you're done testing.

## Result (2026-12-08): WSA can't render Minecraft 1.26.66, a dead end

Tested live after the restart:
- WSA booted fine on Insider 26300. Google sign-in worked, and the Play Store installed Minecraft **1.26.66.1** (x86_64, same version as mcproxy) as an owned purchase.
- The game runs: billing and Marketplace calls load in logcat. But the screen stays **black**, even in an Android-side `adb screencap`.
- Cause: the Android GL driver in WSA (gfxstream "emulation" EGL) exposes only **OpenGL ES 3.0** (`ro.opengles.version=196608`). Minecraft hits `libEGL: called unimplemented OpenGL ES API`, `GL error 0x500` on internal formats, and incomplete framebuffers (`tex not color renderable`).
- Tried: setting WSA's Vulkan driver to D3D12 and restarting the subsystem. No change, because Minecraft still takes the GLES path.
- WSA is discontinued (March 2025), so no upstream fix will come. **Conclusion: WSA is not viable for current Bedrock on this PC.**

Rollback (2026-12-08, user request): everything was removed. That covers the WSA package and its data, `D:\WSA`, `D:\WSA-download`, the 4 Start menu shortcuts (Google, Magisk, Minecraft, Play Store), and the WSA firewall rules. `AllowDevelopmentWithoutDevLicense` is back to 0. VirtualMachinePlatform is disabled (dism 3010) and takes effect after the next restart. Left untouched because they existed before: platform-tools (winget) and `~/.android/adbkey` (Oct 2026).
