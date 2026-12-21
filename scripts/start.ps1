#Requires -Version 5.1
[CmdletBinding()]
param(
    [string]$Launcher = '127.0.0.1:8787',
    [string]$Config = 'config.json',
    [string]$LogFile = 'logs/proxy.log',
    [string]$LogLevel = 'info',
    [int]$TimeoutSec = 20,
    [string[]]$ExtraArgs = @()
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$exe = Join-Path $root 'proxy.exe'

if (-not (Test-Path -LiteralPath $exe)) {
    Write-Error "proxy.exe not found at $exe. Run .\build.ps1 first."
    exit 1
}

$resolvedExe = [System.IO.Path]::GetFullPath($exe)
$existing = @(Get-CimInstance Win32_Process -Filter "Name = 'proxy.exe'" -ErrorAction SilentlyContinue | Where-Object {
    $_.ExecutablePath -and $_.ExecutablePath.Equals($resolvedExe, [System.StringComparison]::OrdinalIgnoreCase)
})
if ($existing.Count -gt 0) {
    $pids = ($existing | ForEach-Object { $_.ProcessId }) -join ', '
    Write-Error "mcproxy is already running (PID: $pids). Stop it first with .\scripts\stop.ps1."
    exit 1
}

# Also refuse to start if something already answers on the launcher address.
$parts = $Launcher.Split(':')
if ($parts.Length -eq 2) {
    $portNum = 0
    if ([int]::TryParse($parts[1], [ref]$portNum)) {
        $tcp = New-Object System.Net.Sockets.TcpClient
        try {
            $ar = $tcp.BeginConnect($parts[0], $portNum, $null, $null)
            if ($ar.AsyncWaitHandle.WaitOne(250, $false) -and $tcp.Connected) {
                $tcp.EndConnect($ar)
                Write-Error "Launcher port $Launcher is already in use by another process."
                exit 1
            }
        } catch {
            # Port is free; continue.
        } finally {
            $tcp.Close()
        }
    }
}

if ($LogFile) {
    $logFull = if ([System.IO.Path]::IsPathRooted($LogFile)) { $LogFile } else { Join-Path $root $LogFile }
    $logDir = Split-Path -Parent $logFull
    if ($logDir -and -not (Test-Path -LiteralPath $logDir)) {
        New-Item -ItemType Directory -Path $logDir -Force | Out-Null
    }
}

$argList = @(
    '-config', $Config,
    '-launcher', $Launcher,
    '-log-file', $LogFile,
    '-log-level', $LogLevel
)
if ($ExtraArgs -and $ExtraArgs.Count -gt 0) {
    $argList += $ExtraArgs
}

# Agent shells and terminals (Claude Code, Orca, ...) run inside a Windows job with
# KILL_ON_JOB_CLOSE, which silently killed the proxy whenever that session ended.
# Start-Process cannot leave the job, so create the process with
# CREATE_BREAKAWAY_FROM_JOB (falls back to a normal start if the job forbids it).
if (-not ('McProxy.Launch' -as [type])) {
    Add-Type -Namespace McProxy -Name Launch -MemberDefinition @'
[StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
public struct STARTUPINFO {
    public int cb; public string lpReserved; public string lpDesktop; public string lpTitle;
    public int dwX; public int dwY; public int dwXSize; public int dwYSize;
    public int dwXCountChars; public int dwYCountChars; public int dwFillAttribute;
    public int dwFlags; public short wShowWindow; public short cbReserved2;
    public IntPtr lpReserved2; public IntPtr hStdInput; public IntPtr hStdOutput; public IntPtr hStdError;
}
[StructLayout(LayoutKind.Sequential)]
public struct PROCESS_INFORMATION { public IntPtr hProcess; public IntPtr hThread; public int dwProcessId; public int dwThreadId; }
[DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
static extern bool CreateProcess(string app, System.Text.StringBuilder cmd, IntPtr pa, IntPtr ta, bool inherit,
    uint flags, IntPtr env, string dir, ref STARTUPINFO si, out PROCESS_INFORMATION pi);
[DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);

// Starts exe in a hidden console window, outside the caller's job when allowed. Returns the PID.
public static int Start(string exe, string cmdLine, string dir) {
    const uint CREATE_NEW_CONSOLE = 0x10, CREATE_BREAKAWAY_FROM_JOB = 0x01000000;
    var si = new STARTUPINFO(); si.cb = Marshal.SizeOf(si);
    si.dwFlags = 1; si.wShowWindow = 0; // STARTF_USESHOWWINDOW, SW_HIDE
    PROCESS_INFORMATION pi;
    if (!CreateProcess(exe, new System.Text.StringBuilder(cmdLine), IntPtr.Zero, IntPtr.Zero, false,
            CREATE_NEW_CONSOLE | CREATE_BREAKAWAY_FROM_JOB, IntPtr.Zero, dir, ref si, out pi)) {
        if (!CreateProcess(exe, new System.Text.StringBuilder(cmdLine), IntPtr.Zero, IntPtr.Zero, false,
                CREATE_NEW_CONSOLE, IntPtr.Zero, dir, ref si, out pi)) {
            throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
        }
    }
    CloseHandle(pi.hThread); CloseHandle(pi.hProcess);
    return pi.dwProcessId;
}
'@
}
$quoted = @($argList | ForEach-Object {
    if ($_ -eq '') {
        '""'
    } elseif ($_ -match '[\s"]') {
        '"' + (($_ -replace '(\\*)"', '$1$1\"') -replace '(\\+)$', '$1$1') + '"'
    } else {
        $_
    }
})
$cmdLine = '"' + $resolvedExe + '" ' + ($quoted -join ' ')
$procId = [McProxy.Launch]::Start($resolvedExe, $cmdLine, $root)
$proc = Get-Process -Id $procId -ErrorAction SilentlyContinue

$url = "http://$Launcher/"
$deadline = (Get-Date).AddSeconds($TimeoutSec)
$ready = $false

while ((Get-Date) -lt $deadline) {
    if (-not $proc -or $proc.HasExited) {
        $code = if ($proc) { $proc.ExitCode } else { 'unknown' }
        $msg = "proxy.exe exited early with code $code."
        if ($LogFile) {
            $logFull = if ([System.IO.Path]::IsPathRooted($LogFile)) { $LogFile } else { Join-Path $root $LogFile }
            if (Test-Path -LiteralPath $logFull) {
                $tail = (Get-Content -LiteralPath $logFull -Tail 10 -ErrorAction SilentlyContinue) -join "`n"
                if ($tail) {
                    $msg = "$msg`nRecent log:`n$tail"
                }
            }
        }
        Write-Error $msg
        exit 1
    }
    try {
        $resp = Invoke-WebRequest -UseBasicParsing -Uri $url -TimeoutSec 2 -ErrorAction Stop
        if ($resp.StatusCode -ge 200 -and $resp.StatusCode -lt 500) {
            $ready = $true
            break
        }
    } catch {
        Start-Sleep -Milliseconds 250
    }
}

if (-not $ready) {
    Write-Error "Timed out after ${TimeoutSec}s waiting for World Launcher at $url (PID $($proc.Id)). Check $LogFile."
    exit 1
}

Write-Host "mcproxy started (PID $($proc.Id)). World Launcher: $url"
