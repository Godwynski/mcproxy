#Requires -Version 5.1
[CmdletBinding()]
param(
    [switch]$SkipTests,
    [switch]$Restart,
    [string]$Version = ""
)

$ErrorActionPreference = 'Stop'
$root = $PSScriptRoot

function Fail([string]$Message) {
    Write-Error $Message
    exit 1
}

function Get-RunningProxyProcesses([string]$ExePath) {
    $resolved = [System.IO.Path]::GetFullPath($ExePath)
    $procs = Get-CimInstance Win32_Process -Filter "Name = 'proxy.exe'" -ErrorAction SilentlyContinue
    $found = @()
    foreach ($p in $procs) {
        if ($p.ExecutablePath -and ($p.ExecutablePath.Equals($resolved, [System.StringComparison]::OrdinalIgnoreCase))) {
            $found += $p
        }
    }
    return $found
}

function Test-FileLocked([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) {
        return $false
    }
    try {
        $fs = [System.IO.File]::Open($Path, [System.IO.FileMode]::Open, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
        $fs.Close()
        return $false
    } catch {
        return $true
    }
}

Push-Location $root
try {
    if (-not $SkipTests) {
        Write-Host 'Running go vet ./...'
        & go vet ./...
        if ($LASTEXITCODE -ne 0) {
            Fail "go vet failed with exit code $LASTEXITCODE"
        }

        Write-Host 'Running go test ./... -count=1'
        & go test ./... -count=1
        if ($LASTEXITCODE -ne 0) {
            Fail "go test failed with exit code $LASTEXITCODE"
        }

        $node = Get-Command node -ErrorAction SilentlyContinue
        if ($node) {
            Write-Host 'Running launcher UI tests (node --test internal/launcher/*.mjs)'
            & $node.Source --test (Get-ChildItem -Path (Join-Path $root 'internal\launcher') -Filter '*.mjs' | ForEach-Object FullName)
            if ($LASTEXITCODE -ne 0) {
                Fail "launcher UI tests failed with exit code $LASTEXITCODE"
            }
        } else {
            Write-Warning 'node not found: launcher UI tests skipped.'
        }
    }

    # Workspace rules (docs/CONVENTIONS.md): same gate as .githooks/pre-commit, fails the build on errors.
    $py = Get-Command python -ErrorAction SilentlyContinue
    if ($py) {
        Write-Host 'Checking workspace rules (scripts/check.py)...'
        if (-not $SkipTests) {
            # unittest reports on stderr; PS 5.1 turns that into fatal errors under 'Stop'.
            $prevEap = $ErrorActionPreference
            $ErrorActionPreference = 'Continue'
            $out = & $py.Source -I (Join-Path $root 'scripts\test_check.py') 2>&1 | ForEach-Object { "$_" }
            $testExit = $LASTEXITCODE
            $ErrorActionPreference = $prevEap
            if ($testExit -ne 0) {
                $out | Write-Host
                Fail 'scripts/test_check.py failed'
            }
            Write-Host 'scripts/test_check.py OK'
        }
        & $py.Source -I (Join-Path $root 'scripts\check.py')
        if ($LASTEXITCODE -ne 0) {
            Fail 'workspace rules failed: fix the errors above (docs/CONVENTIONS.md)'
        }
    }
    # Install the shared commit gate for every agent that builds here.
    if ((Get-Command git -ErrorAction SilentlyContinue) -and (Test-Path (Join-Path $root '.git'))) {
        $hooksPath = (& git config core.hooksPath 2>$null)
        if ($hooksPath -ne '.githooks') {
            & git config core.hooksPath .githooks
            Write-Host 'Installed git hooks: core.hooksPath = .githooks'
        }
    }

    # System map self-heal: never fails the build, only warns (see map/CONTEXT.md, Healing).
    $python = Get-Command python -ErrorAction SilentlyContinue
    $healer = Join-Path (Join-Path (Join-Path $root 'map') '_tools') 'heal.py'
    if ($python -and (Test-Path -LiteralPath $healer)) {
        Write-Host 'Healing System map (map/_tools/heal.py)...'
        $prevEap = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        & $python.Source -I $healer | Select-Object -Last 1 | Write-Host
        $healExit = $LASTEXITCODE
        $ErrorActionPreference = $prevEap
        if ($healExit -ne 0) {
            Write-Warning 'System map needs healing: see map/_status.md.'
        }
    }

    $commit = 'none'
    $gitCmd = Get-Command git -ErrorAction SilentlyContinue
    # Only ask git inside a repo: with ErrorActionPreference=Stop, git's stderr is fatal in PS 5.1.
    if ($gitCmd -and (Test-Path (Join-Path $root '.git'))) {
        $gitRev = (& git rev-parse --short HEAD 2>$null)
        if ($LASTEXITCODE -eq 0 -and $gitRev) {
            $commit = ($gitRev | Select-Object -First 1).Trim()
        }
        if (-not $Version) {
            $gitDesc = (& git describe --tags --always --dirty 2>$null)
            if ($LASTEXITCODE -eq 0 -and $gitDesc) {
                $Version = ($gitDesc | Select-Object -First 1).Trim()
            }
        }
    }
    if (-not $Version) {
        $Version = 'dev'
    }
    $buildDate = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
    $ldflags = "-X mcproxy/internal/version.Version=$Version -X mcproxy/internal/version.Commit=$commit -X mcproxy/internal/version.BuildDate=$buildDate"

    $exePath = Join-Path $root 'proxy.exe'
    $tmpPath = Join-Path $root 'proxy.exe.tmp'
    $prevPath = Join-Path $root 'proxy.prev.exe'

    if (Test-Path -LiteralPath $tmpPath) {
        Remove-Item -LiteralPath $tmpPath -Force
    }

    Write-Host "Building proxy.exe ($Version, $commit, $buildDate)"
    & go build -trimpath -ldflags $ldflags -o $tmpPath ./cmd/proxy
    if ($LASTEXITCODE -ne 0) {
        if (Test-Path -LiteralPath $tmpPath) {
            Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
        }
        Fail "go build ./cmd/proxy failed with exit code $LASTEXITCODE"
    }

    $running = @(Get-RunningProxyProcesses $exePath)
    $locked = Test-FileLocked $exePath
    $wasRunning = ($running.Count -gt 0) -or $locked

    if ($wasRunning) {
        if (-not $Restart) {
            Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
            Fail 'proxy.exe is currently running (file is locked). Stop it first with .\scripts\stop.ps1 or re-run .\build.ps1 -Restart.'
        }
        Write-Host 'Stopping running proxy.exe (-Restart)...'
        $stopScript = Join-Path (Join-Path $root 'scripts') 'stop.ps1'
        & $stopScript
        if ($LASTEXITCODE -ne 0) {
            Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
            Fail "scripts\stop.ps1 failed with exit code $LASTEXITCODE"
        }
        $deadline = (Get-Date).AddSeconds(10)
        while ((Test-FileLocked $exePath) -and (Get-Date) -lt $deadline) {
            Start-Sleep -Milliseconds 200
        }
        if (Test-FileLocked $exePath) {
            Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
            Fail 'proxy.exe is still locked after stopping it.'
        }
    }

    $backedUp = $false
    try {
        if (Test-Path -LiteralPath $exePath) {
            if (Test-Path -LiteralPath $prevPath) {
                Remove-Item -LiteralPath $prevPath -Force
            }
            Move-Item -LiteralPath $exePath -Destination $prevPath -Force
            $backedUp = $true
        }
        Move-Item -LiteralPath $tmpPath -Destination $exePath -Force
    } catch {
        if (Test-Path -LiteralPath $tmpPath) {
            Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
        }
        if ($backedUp -and -not (Test-Path -LiteralPath $exePath) -and (Test-Path -LiteralPath $prevPath)) {
            Move-Item -LiteralPath $prevPath -Destination $exePath -Force -ErrorAction SilentlyContinue
        }
        Fail "Failed to swap proxy.exe: $($_.Exception.Message)"
    }

    $relayCmdDir = Join-Path (Join-Path $root 'cmd') 'mumu-relay'
    if (Test-Path -LiteralPath $relayCmdDir) {
        $prevGOOS = $env:GOOS
        $prevGOARCH = $env:GOARCH
        $prevCGO = $env:CGO_ENABLED
        try {
            $env:GOOS = 'linux'
            $env:CGO_ENABLED = '0'
            $relayTargets = @(
                @{ Arch = 'amd64'; Name = 'mumu-relay' },
                @{ Arch = 'arm64'; Name = 'mumu-relay-arm64' }
            )
            foreach ($target in $relayTargets) {
                $relayOut = Join-Path $root $target.Name
                $relayTmp = Join-Path $root "$($target.Name).tmp"
                $env:GOARCH = $target.Arch
                Write-Host "Cross-building $($target.Name) (linux/$($target.Arch))..."
                & go build -trimpath -ldflags '-s -w' -o $relayTmp ./cmd/mumu-relay
                if ($LASTEXITCODE -ne 0) {
                    if (Test-Path -LiteralPath $relayTmp) {
                        Remove-Item -LiteralPath $relayTmp -Force -ErrorAction SilentlyContinue
                    }
                    Fail "go build ./cmd/mumu-relay (linux/$($target.Arch)) failed with exit code $LASTEXITCODE"
                }
                Move-Item -LiteralPath $relayTmp -Destination $relayOut -Force
            }
        } finally {
            $env:GOOS = $prevGOOS
            $env:GOARCH = $prevGOARCH
            $env:CGO_ENABLED = $prevCGO
        }
    } else {
        Write-Warning 'Skipping mumu-relay cross-build: ./cmd/mumu-relay not found in this workspace.'
    }

    if ($Restart) {
        Write-Host 'Starting proxy.exe via scripts\start.ps1...'
        $startScript = Join-Path (Join-Path $root 'scripts') 'start.ps1'
        & $startScript
        if ($LASTEXITCODE -ne 0) {
            Fail "scripts\start.ps1 failed with exit code $LASTEXITCODE"
        }
    }

    Write-Host "Build succeeded: $exePath"
} finally {
    Pop-Location
}
