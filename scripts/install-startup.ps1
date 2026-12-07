#Requires -Version 5.1
[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$startScript = Join-Path $PSScriptRoot 'start.ps1'

if (-not (Test-Path -LiteralPath $startScript)) {
    Write-Error "start.ps1 not found at $startScript"
    exit 1
}

$startupDir = [Environment]::GetFolderPath('Startup')
if (-not (Test-Path -LiteralPath $startupDir)) {
    New-Item -ItemType Directory -Path $startupDir -Force | Out-Null
}

$shortcutPath = Join-Path $startupDir 'mcproxy.lnk'
$shell = New-Object -ComObject WScript.Shell
$shortcut = $shell.CreateShortcut($shortcutPath)
$shortcut.TargetPath = 'powershell.exe'
$shortcut.Arguments = "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$startScript`""
$shortcut.WorkingDirectory = $root
$shortcut.WindowStyle = 7
$shortcut.Description = 'Start mcproxy in the background on user sign-in'
$shortcut.Save()

Write-Host "Installed startup shortcut: $shortcutPath"
