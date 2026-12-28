# Installs or updates the Fast Travel Companion on Windows from the latest
# companion release, then starts it:
#
#   irm https://raw.githubusercontent.com/DoubleGremlin181/fast-travel-app/main/companion/install.ps1 | iex
#
# The download is checked against the release's SHA256SUMS. Files fetched this
# way carry no "downloaded from the internet" mark, so SmartScreen does not
# prompt for the unsigned executable.
#
# Environment overrides:
#   FT_COMPANION_VERSION   install this version (e.g. 1.2.0) instead of the latest
#   FT_COMPANION_DIR       install directory (default %LOCALAPPDATA%\Programs\FastTravelCompanion)
#   FT_COMPANION_NO_START  set to skip starting the companion afterwards
#   FT_COMPANION_BASE_URL  download assets from here instead of GitHub (testing)

$ErrorActionPreference = 'Stop'
[Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

$Repo = 'DoubleGremlin181/fast-travel-app'
$Asset = 'fast-travel-companion-windows-amd64.exe'
$InstallDir = if ($env:FT_COMPANION_DIR) { $env:FT_COMPANION_DIR } else { Join-Path $env:LOCALAPPDATA 'Programs\FastTravelCompanion' }
$Target = Join-Path $InstallDir 'fast-travel-companion.exe'

if ($env:FT_COMPANION_BASE_URL) {
    $Base = $env:FT_COMPANION_BASE_URL
    $Version = if ($env:FT_COMPANION_VERSION) { $env:FT_COMPANION_VERSION } else { 'custom' }
} else {
    $Version = $env:FT_COMPANION_VERSION
    if (-not $Version) {
        # Companion releases share the release list with the app, so "latest"
        # is not necessarily a companion release: take the newest companion-v* tag.
        $releases = Invoke-RestMethod -UseBasicParsing "https://api.github.com/repos/$Repo/releases?per_page=100"
        $tag = ($releases | Where-Object { $_.tag_name -like 'companion-v*' } | Select-Object -First 1).tag_name
        if (-not $tag) { throw "Could not find a companion release at https://github.com/$Repo/releases" }
        $Version = $tag -replace '^companion-v', ''
    }
    $Base = "https://github.com/$Repo/releases/download/companion-v$Version"
}

$Work = Join-Path ([IO.Path]::GetTempPath()) ("ft-companion-" + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Work | Out-Null
try {
    Write-Host "Downloading Fast Travel Companion $Version..."
    $Download = Join-Path $Work $Asset
    Invoke-WebRequest -UseBasicParsing -Uri "$Base/$Asset" -OutFile $Download
    $Sums = (Invoke-WebRequest -UseBasicParsing -Uri "$Base/SHA256SUMS").Content
    if ($Sums -is [byte[]]) { $Sums = [Text.Encoding]::UTF8.GetString($Sums) }

    $Expected = $null
    foreach ($line in ($Sums -split "`n")) {
        $parts = $line.Trim() -split '\s+', 2
        if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $Asset) { $Expected = $parts[0] }
    }
    if (-not $Expected) { throw "SHA256SUMS has no entry for $Asset." }
    $Actual = (Get-FileHash -Algorithm SHA256 -Path $Download).Hash
    if ($Actual -ne $Expected) { throw "Checksum mismatch for $Asset - the download is corrupt or was tampered with." }

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    if (Test-Path $Target) {
        Write-Host 'Stopping the running companion...'
        try { Start-Process -FilePath $Target -ArgumentList '--stop' -Wait -WindowStyle Hidden } catch { }
        Start-Sleep -Seconds 1
    }
    Copy-Item -Force -Path $Download -Destination $Target
    Write-Host "Installed to $Target"

    if (-not $env:FT_COMPANION_NO_START) {
        # Started by you (not at login), so it opens its setup page with the pairing code.
        Start-Process -FilePath $Target
        Write-Host 'Started. Its setup page shows a code: enter it in the Fast Travel extension under Settings -> Local Search.'
        Write-Host "It starts automatically at login. To remove it later: `"$Target`" --uninstall"
    }
} finally {
    Remove-Item -Recurse -Force -Path $Work -ErrorAction SilentlyContinue
}
