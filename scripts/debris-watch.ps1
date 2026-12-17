# Unattended Ancient Debris run: waits until you start the debris miner, then keeps it going and stops
# immediately on low pickaxe durability, no food/low hunger, low health, or serious stops. Minor stops
# are judged by agy (Antigravity) and restarted. Log: logs\debris-watch.log.
#   .\scripts\debris-watch.ps1            # watch and shut down at the end
#   .\scripts\debris-watch.ps1 -NoShutdown
param([int]$IntervalSec = 20, [int]$MaxRestarts = 6, [int]$StallMin = 10, [int]$MinHealth = 10, [switch]$NoShutdown)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$base = 'http://127.0.0.1:8787'
$log = Join-Path $root 'logs\debris-watch.log'
New-Item -ItemType Directory -Force (Split-Path $log) | Out-Null

function Write-Log($msg) { "$(Get-Date -Format s) $msg" | Out-File $log -Append -Encoding utf8 }
function Get-Api($path) { Invoke-RestMethod "$base$path" -TimeoutSec 10 }
function Send-Api($path, $body) {
    Invoke-RestMethod "$base$path" -Method Post -TimeoutSec 60 -Headers @{ Origin = $base } `
        -ContentType 'application/json' -Body ($body | ConvertTo-Json -Compress)
}
function Start-Miner { Send-Api '/api/command' @{ Line = '.autotunnel start debris 0' } | Out-Null; Write-Log 'started .autotunnel start debris 0' }

function Stop-All($why) {
    Write-Log "FINAL: $why"
    try { Send-Api '/api/command' @{ Line = '.autotunnel stop' } | Out-Null } catch {}
    & (Join-Path $root 'scripts\stop.ps1') *>> $log
    if ($NoShutdown) { Write-Log 'NoShutdown set: not shutting down'; exit 0 }
    Write-Log 'shutting down the PC in 60 s'
    shutdown.exe /s /t 60 /c "mcproxy debris run ended: $why"
    exit 0
}

# Ask agy whether a stop is a minor hiccup that a restart fixes. Defaults to SERIOUS if agy fails.
function Test-Minor($reason, $context) {
    $prompt = @"
An automated Minecraft Bedrock Ancient Debris miner (mcproxy AutoTunnel) stopped. Decide if restarting it
is safe and likely to work. MINOR = transient or position problem a fresh route fixes (no safe way on,
route dropped, out of reach, stuck, unloaded chunk, planning failed, debris skipped). SERIOUS = danger
or a condition a restart cannot fix (low health, hostile mob, player dead, lava hit, inventory full of
keepers, no food, low pickaxe or armour durability, disconnected, kicked).
Stop reason: $reason
Recent proxy messages:
$context
Answer with exactly one word: MINOR or SERIOUS.
"@
    try {
        $out = & agy --model gemini-4-neon --print-timeout 120s -p $prompt 2>&1 | Out-String
        Write-Log "agy: $($out.Trim())"
        return $out -match '\bMINOR\b' -and $out -notmatch '\bSERIOUS\b'
    } catch { Write-Log "agy failed: $_"; return $false }
}

$foodNames = @(
    'cooked_beef', 'cooked_porkchop', 'cooked_chicken', 'cooked_mutton', 'cooked_rabbit',
    'cooked_cod', 'cooked_salmon', 'cooked_fish',
    'bread', 'baked_potato', 'golden_carrot', 'carrot',
    'apple', 'golden_apple', 'enchanted_golden_apple',
    'melon_slice', 'sweet_berries', 'glow_berries', 'cookie', 'pumpkin_pie',
    'beetroot', 'potato', 'dried_kelp',
    'mushroom_stew', 'rabbit_stew', 'beetroot_soup', 'suspicious_stew'
)
function Get-FoodCount($items) {
    $n = 0
    foreach ($it in @($items)) {
        if ($it.count -gt 0 -and ($foodNames -contains ($it.name -replace '^minecraft:', ''))) { $n += [int]$it.count }
    }
    return $n
}

$seq = 0
try { $seq = ((Get-Api '/api/feed?after=0').lines | Measure-Object seq -Maximum).Maximum } catch {}
$recent = New-Object System.Collections.Generic.List[string]
$restarts = New-Object System.Collections.Generic.List[datetime]
$lastStatus = ''; $lastChange = Get-Date; $rejoins = 0; $apiFails = 0; $ending = $null; $endBy = $null; $armed = $false
Write-Log "watch started (feed seq $seq)"

while ($true) {
    Start-Sleep -Seconds $IntervalSec
    try { $live = Get-Api '/api/live'; $apiFails = 0 } catch {
        $apiFails++; Write-Log "proxy unreachable ($apiFails): $_"
        if ($apiFails -ge 6 -and $armed) { Stop-All 'proxy unreachable for 2 minutes' }
        continue
    }
    try {
        foreach ($l in (Get-Api "/api/feed?after=$seq").lines) {
            $seq = [math]::Max($seq, [int]$l.seq); $recent.Add(($l.text -replace '§.', ''))
            if ($recent.Count -gt 25) { $recent.RemoveAt(0) }
        }
    } catch {}
    $context = ($recent | Select-Object -Last 12) -join "`n"

    # Immediate stop on low pickaxe durability, low health, or no food / low hunger.
    if ($armed -and $context -match 'durability below reserve') { Stop-All 'pickaxe durability low' }
    if ($armed -and $context -match 'low health') { Stop-All 'low health' }
    if ($armed -and $context -match 'low food|low hunger|food reserve reached') { Stop-All 'no food / low hunger' }

    if (-not $live.in_game) {
        if (-not $armed) { continue }
        if (++$rejoins -gt 3) { Stop-All 'could not rejoin the Realm 3 times' }
        $id = (Get-Api '/api/realms').active_id
        Write-Log "not in game: rejoining Realm $id (try $rejoins)"
        try { Send-Api '/api/realm/play' @{ ID = $id } | Out-Null } catch { Write-Log "rejoin failed: $_" }
        Start-Sleep -Seconds 90
        continue
    }
    $rejoins = 0
    $s = $live.state
    if ($armed -and $s.dead) { Stop-All 'player died' }
    if ($armed -and $s.health -gt 0 -and $s.health -le $MinHealth) { Stop-All "low health ($($s.health) <= $MinHealth)" }
    if ($armed -and $s.hunger -le 1) { Stop-All "low hunger ($($s.hunger) <= 1)" }
    if ($armed -and $s.items -and (Get-FoodCount $s.items) -le 0) { Stop-All 'no food left' }

    $status = "$($s.tunnel)"
    $running = $status -match '^AutoTunnel \[' -and $status -notmatch '\[(halted|off)\]'
    if (-not $armed) { if ($running) { $armed = $true; Write-Log "miner running, watching: $status" }; continue }
    if ($running) {
        $key = $status -replace '\(.*\)$', ''  # progress, dug and debris counts
        if ($key -ne $lastStatus) { $lastStatus = $key; $lastChange = Get-Date; continue }
        if (((Get-Date) - $lastChange).TotalMinutes -lt $StallMin) { continue }
        Write-Log "no progress for $StallMin min: $status"
        try { Send-Api '/api/command' @{ Line = '.autotunnel stop' } | Out-Null } catch {}
        $reason = "no progress for $StallMin minutes ($status)"
    } else {
        $reason = ($recent | Where-Object { $_ -match '^AutoTunnel' } | Select-Object -Last 1)
        if (-not $reason) { $reason = 'AutoTunnel is not running' }
    }
    $lastStatus = ''; $lastChange = Get-Date

    $cut = (Get-Date).AddMinutes(-30)
    $restarts.RemoveAll({ param($t) $t -lt $cut }) | Out-Null
    if ($restarts.Count -ge $MaxRestarts) { Stop-All "$MaxRestarts restarts in 30 min, last: $reason" }
    Write-Log "stopped: $reason (health $($s.health), hunger $($s.hunger))"
    if (-not (Test-Minor $reason $context)) { Stop-All "serious stop: $reason" }
    $restarts.Add((Get-Date))
    Start-Miner
}
