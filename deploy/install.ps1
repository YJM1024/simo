# deploy/install.ps1 -- first-time install of a Simo portable package
#
# What it does:
#   - verifies the optional zip checksum and every file in either Windows package format
#   - installs package files into <InstallDir>\app (no deletion of existing dirs)
#   - initializes <DataDir> (default <InstallDir>\data) and seeds config.local.json if absent
#   - writes <InstallDir>\current.json, launch.ps1, start.cmd (double-click launcher)
#   - optional -Start: starts in background and waits for /api/health
#
# Usage:
#   powershell -NoProfile -ExecutionPolicy Bypass -File deploy\install.ps1 -Package .\deploy\dist\simo-M29-...-win-x64.zip
#   ... -InstallDir C:\Simo -DataDir C:\SimoData -Port 8787 -Start
# NOTE: keep this file ASCII-only (Windows PowerShell 5.1 misreads UTF-8 without BOM).

param(
  [Parameter(Mandatory = $true)][string]$Package,
  [string]$InstallDir = '',
  [string]$DataDir = '',
  [int]$Port = 8787,
  [switch]$Start,
  [switch]$Force
)

$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot 'portable-package.ps1')
function Fail([string]$m) { Write-Host ("[install] ERROR: " + $m); exit 1 }
function Info([string]$m) { Write-Host ("[install] " + $m) }

$Package = [System.IO.Path]::GetFullPath($Package)
if (-not (Test-Path $Package)) { Fail "package not found: $Package" }
if (-not $InstallDir) { $InstallDir = Join-Path $env:LOCALAPPDATA 'Simo' }
$InstallDir = [System.IO.Path]::GetFullPath($InstallDir)
if (-not $DataDir) { $DataDir = Join-Path $InstallDir 'data' }
$DataDir = [System.IO.Path]::GetFullPath($DataDir)
$appDir = Join-Path $InstallDir 'app'
$currentPath = Join-Path $InstallDir 'current.json'

if ((Test-Path $currentPath) -and -not $Force) {
  Fail "already installed ($currentPath). Use deploy\upgrade.ps1 for upgrades, or pass -Force to reinstall over it."
}

$stage = Join-Path ([System.IO.Path]::GetTempPath()) ("simo-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $stage | Out-Null
try {
  $manifest = Expand-SimoPortablePackage $Package $stage
  Info "installing version $($manifest.version) -> $appDir"
  New-Item -ItemType Directory -Force -Path $appDir, $DataDir | Out-Null
  Copy-Item -Path (Join-Path $stage '*') -Destination $appDir -Recurse -Force
} finally {
  Remove-Item -LiteralPath $stage -Recurse -Force
}

# init data dir + seed config (never overwrite an existing key file)
$cfg = Join-Path $DataDir 'config.local.json'
$cfgExample = Join-Path $appDir 'config.example.json'
if ((-not (Test-Path $cfg)) -and (Test-Path $cfgExample)) {
  Copy-Item -Path $cfgExample -Destination $cfg -Force
  # strip UTF-8 BOM if present: simo (Go) rejects a BOM in config.local.json
  $raw = [System.IO.File]::ReadAllText($cfg)
  if ($raw.Length -gt 0 -and $raw[0] -eq [char]0xFEFF) { $raw = $raw.Substring(1) }
  [System.IO.File]::WriteAllText($cfg, $raw, (New-Object System.Text.UTF8Encoding($false)))
  Info "seeded $cfg (fill apiKey, or keep -Model mock)"
}

$record = [ordered]@{
  version = [string]$manifest.version; appDir = $appDir; dataDir = $DataDir; port = $Port
  installedAt = (Get-Date).ToString('o'); package = $Package
} 
$record | ConvertTo-Json -Depth 4 | Set-Content -Path $currentPath -Encoding UTF8

$launchPs1 = @'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
$cur = Get-Content (Join-Path $here 'current.json') -Raw | ConvertFrom-Json
$start = Join-Path $cur.appDir 'start.ps1'
$argv = @('-DataDir', $cur.dataDir, '-Listen', ('127.0.0.1:' + $cur.port))
$argv += $args
& powershell -NoProfile -ExecutionPolicy Bypass -File $start @argv
exit $LASTEXITCODE
'@
Set-Content -Path (Join-Path $InstallDir 'launch.ps1') -Value $launchPs1 -Encoding UTF8
$startCmd = @"
@echo off
rem Simo launcher (double-click). Extra args are forwarded, e.g. start.cmd -Model mock
cd /d "%~dp0"
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0launch.ps1" %*
"@
Set-Content -Path (Join-Path $InstallDir 'start.cmd') -Value $startCmd -Encoding ASCII

Info "installed: $InstallDir"
Info "launch:    $InstallDir\start.cmd"
Info "data:      $DataDir"
if ($Start) {
  Info "starting in background ..."
  $startArgs = @('-NoProfile','-ExecutionPolicy','Bypass','-File',(Join-Path $appDir 'start.ps1'),'-DataDir',$DataDir,'-Listen',("127.0.0.1:" + $Port),'-Background')
  & powershell @startArgs
  if ($LASTEXITCODE -ne 0) { Fail "start.ps1 failed (exit $LASTEXITCODE)" }
}
Info "done. Next: fill $cfg and run `"$InstallDir\start.cmd`" (or start.cmd -Model mock)."
