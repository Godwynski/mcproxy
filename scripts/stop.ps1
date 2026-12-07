#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$Launcher = '127.0.0.1:8787',
    [int]$TimeoutSec = 8,
    [switch]$Force
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$exe = [System.IO.Path]::GetFullPath((Join-Path $root 'proxy.exe'))

$procs = @(Get-CimInstance Win32_Process -Filter "Name = 'proxy.exe'" -ErrorAction SilentlyContinue | Where-Object {
    $_.ExecutablePath -and $_.ExecutablePath.Equals($exe, [System.StringComparison]::OrdinalIgnoreCase)
})

if ($procs.Count -eq 0) {
    Write-Host 'mcproxy is not running.'
    exit 0
}

if ($Force) {
    foreach ($p in $procs) {
        $id = [int]$p.ProcessId
        Write-Host "Force-stopping mcproxy (PID $id)..."
        Stop-Process -Id $id -Force -ErrorAction SilentlyContinue
    }
} else {
    $launcherAddr = $Launcher
    if (-not $PSBoundParameters.ContainsKey('Launcher')) {
        foreach ($p in $procs) {
            if ($p.CommandLine -and $p.CommandLine -match '-launcher\s+["'']?([^"''\s]+)') {
                $launcherAddr = $Matches[1]
                break
            }
        }
    }
    $url = "http://$launcherAddr/api/shutdown"
    Write-Host "Requesting graceful shutdown via $url..."
    try {
        $null = Invoke-WebRequest -UseBasicParsing -Method Post -Uri $url `
            -Headers @{ Origin = "http://$launcherAddr" } `
            -ContentType 'application/json' -Body '{}' -TimeoutSec 2 -ErrorAction Stop
    } catch {
        Write-Warning "Graceful shutdown request failed ($($_.Exception.Message)); will wait briefly then force-stop."
    }
}

$deadline = (Get-Date).AddSeconds($TimeoutSec)
while ((Get-Date) -lt $deadline) {
    $stillUp = @()
    foreach ($p in $procs) {
        $live = Get-Process -Id ([int]$p.ProcessId) -ErrorAction SilentlyContinue
        if ($live) {
            $stillUp += $live
        }
    }
    if ($stillUp.Count -eq 0) {
        Write-Host 'mcproxy stopped.'
        exit 0
    }
    Start-Sleep -Milliseconds 200
}

foreach ($p in $procs) {
    $live = Get-Process -Id ([int]$p.ProcessId) -ErrorAction SilentlyContinue
    if ($live) {
        Write-Warning "PID $($live.Id) did not exit within ${TimeoutSec}s; forcing termination."
        Stop-Process -Id $live.Id -Force -ErrorAction SilentlyContinue
    }
}

Write-Host 'mcproxy stopped.'
