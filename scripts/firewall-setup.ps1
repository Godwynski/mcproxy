# One-time setup (needs admin once). Allows proxy.exe on every network profile
# so rebuilding it in place never brings up the Windows Firewall prompt again,
# and deletes rules left behind by temporary go-build / test binaries.
if (-not ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Start-Process powershell -Verb RunAs -Wait -ArgumentList "-NoProfile -ExecutionPolicy Bypass -File `"$PSCommandPath`""
    exit
}

$repoRoot = Split-Path $PSScriptRoot -Parent
$exe = Join-Path $repoRoot 'proxy.exe'
Get-NetFirewallRule -DisplayName 'mcproxy' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
foreach ($proto in 'UDP', 'TCP') {
    New-NetFirewallRule -DisplayName 'mcproxy' -Direction Inbound -Action Allow -Profile Any -Program $exe -Protocol $proto | Out-Null
}

$stale = Get-NetFirewallApplicationFilter | Where-Object {
    $_.Program -match '\\(go-build\d+|mcproxy-[^\\]+\.exe$)' -and -not (Test-Path $_.Program)
}
$stale | Get-NetFirewallRule | Remove-NetFirewallRule
$logPath = Join-Path $repoRoot 'logs\firewall-setup.log'
$logDir = Split-Path -Parent $logPath
if (-not (Test-Path -LiteralPath $logDir)) {
    New-Item -ItemType Directory -Path $logDir -Force | Out-Null
}
"Allowed $exe; removed $(@($stale).Count) stale rules." | Out-File $logPath -Encoding utf8
