# agy-byom one-liner installer (Windows PowerShell).
#
#   irm https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.ps1 | iex
#
# Downloads the latest release binary (no Go needed), installs the background
# service + Antigravity integration and the BYOM Studio plugin.
#
# Env overrides:
#   $env:AGY_BYOM_VERSION         pin a tag (default: latest)
#   $env:AGY_BYOM_SKIP_CHECKSUM=1 skip SHA-256 verification (NOT recommended)

$ErrorActionPreference = "Stop"
$Repo = "minhdevtry/agy-byom"
$BinDir = Join-Path $env:LOCALAPPDATA "agy-byom\bin"
$BinPath = Join-Path $BinDir "agy-byom.exe"
$OldBinPath = "$BinPath.old"

$Arch = if ([Environment]::Is64BitOperatingSystem) {
    if ($env:PROCESSOR_ARCHITECTURE -eq "ARM64") {
        throw "No Windows arm64 release binary is published yet; build from source (see the repository README)."
    }
    "amd64"
} else { throw "32-bit Windows is not supported." }

if ($env:AGY_BYOM_VERSION) {
    $BaseUrl = "https://github.com/$Repo/releases/download/$($env:AGY_BYOM_VERSION)"
    $Tag = $env:AGY_BYOM_VERSION
} else {
    $BaseUrl = "https://github.com/$Repo/releases/latest/download"
    $Tag = "latest"
}
$Asset = "agy-byom-windows-$Arch.exe"

Write-Host "==> Installing agy-byom ($Tag, windows/$Arch)..."
New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
$Tmp = Join-Path $env:TEMP "agy-byom-download.exe"

try {
    try {
        Invoke-WebRequest -Uri "$BaseUrl/$Asset" -OutFile $Tmp -UseBasicParsing
    } catch {
        throw "Could not download $Asset. If no release exists yet, clone the repo and run install.ps1 (requires Go 1.26+). Original error: $_"
    }

    # Verify SHA-256 checksum. Fail closed: a missing/unreadable SHA256SUMS.txt or
    # a missing entry for this asset aborts the install, unless the user explicitly
    # opts out with $env:AGY_BYOM_SKIP_CHECKSUM = "1".
    if ($env:AGY_BYOM_SKIP_CHECKSUM -eq "1") {
        Write-Warning "AGY_BYOM_SKIP_CHECKSUM=1 - skipping SHA-256 verification."
        Write-Warning "The downloaded binary will be installed WITHOUT integrity checks."
    } else {
        try {
            $RawSums = (Invoke-WebRequest -Uri "$BaseUrl/SHA256SUMS.txt" -UseBasicParsing).Content
            # Windows PowerShell 5.1 returns .Content as byte[], and splitting
            # that yields integers, so no checksum line ever matches (#34).
            $Sums = if ($RawSums -is [byte[]]) { [System.Text.Encoding]::UTF8.GetString($RawSums) } else { [string]$RawSums }
            $Sums = $Sums.TrimStart([char]0xFEFF)
        } catch {
            throw "Could not download $BaseUrl/SHA256SUMS.txt - refusing to install an unverified binary. Set `$env:AGY_BYOM_SKIP_CHECKSUM = '1' to skip verification (not recommended). Original error: $_"
        }
        # Match the exact asset name in field 2 (same semantics as get.sh).
        $Line = ($Sums -split "\r?\n") |
            ForEach-Object { $_.Trim() } |
            Where-Object {
                $Fields = $_ -split "\s+", 2
                if ($Fields.Count -lt 2) { return $false }
                $Name = $Fields[1].TrimStart("*").Trim()
                ($Name -eq $Asset) -or ($Name -eq "*$Asset")
            } | Select-Object -First 1
        if (-not $Line) {
            throw "No checksum entry for $Asset in SHA256SUMS.txt - refusing to install an unverified binary. Set `$env:AGY_BYOM_SKIP_CHECKSUM = '1' to skip verification (not recommended)."
        }
        $Expected = ($Line -split "\s+")[0].Trim().ToLower()
        $Actual = (Get-FileHash $Tmp -Algorithm SHA256).Hash.ToLower()
        if ($Actual -ne $Expected) { throw "Checksum mismatch for $Asset - aborting." }
        Write-Host "Checksum verified"
    }

    # Windows locks a running .exe against in-place overwrite (ERROR_ACCESS_DENIED),
    # so stop existing agy-byom process(es) and stage the old binary out of the way.
    # If an earlier .old file is still locked (e.g. by a running MCP process), fall back
    # to a unique timestamped backup path so back-to-back updates still succeed.
    $MovedOld = $false
    $BackupPath = $OldBinPath
    if (Test-Path $BinPath) {
        $Procs = Get-Process -Name "agy-byom" -ErrorAction SilentlyContinue
        if ($Procs) {
            Write-Host "Stopping running agy-byom process(es)..."
            $Procs | Stop-Process -Force -ErrorAction SilentlyContinue
        }

        $MaxAttempts = 5
        for ($Attempt = 1; $Attempt -le $MaxAttempts; $Attempt++) {
            try {
                if (Test-Path $BackupPath) {
                    try {
                        Remove-Item -Force $BackupPath -ErrorAction Stop
                    } catch {
                        $BackupPath = "$BinPath.old.$PID-$(Get-Date -Format 'yyyyMMddHHmmss')"
                    }
                }
                Move-Item -Force $BinPath $BackupPath -ErrorAction Stop
                $MovedOld = $true
                break
            } catch {
                if ($Attempt -eq $MaxAttempts) {
                    throw "Could not replace $BinPath (is agy-byom still running or locked?): $_"
                }
                Start-Sleep -Milliseconds 200
            }
        }
    }

    try {
        Move-Item -Force $Tmp $BinPath -ErrorAction Stop
    } catch {
        if ($MovedOld -and (Test-Path $BackupPath) -and -not (Test-Path $BinPath)) {
            Move-Item -Force $BackupPath $BinPath -ErrorAction SilentlyContinue
        }
        throw
    }
    Write-Host "Downloaded release binary: $BinPath"
} finally {
    if (Test-Path $Tmp) {
        Remove-Item -Force $Tmp -ErrorAction SilentlyContinue
    }
}

# Add BinDir to User PATH if missing
$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($UserPath -split ";") -notcontains $BinDir) {
    [Environment]::SetEnvironmentVariable("Path", "$UserPath;$BinDir", "User")
    $env:Path = "$env:Path;$BinDir"
    Write-Host "Added $BinDir to user PATH (restart terminals to pick it up)"
}

Write-Host "==> Installing background service & Antigravity integration..."
& $BinPath install --sync
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Get-ChildItem -Path $BinDir -Filter "agy-byom.exe.old*" -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue

Write-Host "==> Installing BYOM Studio plugin..."
& $BinPath install-plugin
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

Write-Host "==> Running diagnostics..."
& $BinPath doctor

Write-Host ""
Write-Host "Ready!"
Write-Host "  1. Open Antigravity (App 2.0 or IDE) -> BYOM Studio sidecar"
Write-Host "  2. Pick a provider preset, click Detect Local (Ollama/LM Studio), or Sign in with ChatGPT."
Write-Host "  3. Save & Apply and restart Antigravity once - your models appear in the picker, Orchestrator, and Executor."