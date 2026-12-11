# Shared validation for Windows archives from Settings and package.ps1.
# Launch managed installations with the deployment tools' own launcher.

function Get-SimoPortableLauncher {
  Join-Path (Split-Path -Parent $PSScriptRoot) 'start.ps1'
}

function Expand-SimoPortablePackage([string]$Package, [string]$Stage) {
  if (-not (Test-Path -LiteralPath $Package -PathType Leaf)) { throw "package not found: $Package" }
  $sidecar = $Package + '.sha256'
  if (Test-Path -LiteralPath $sidecar -PathType Leaf) {
    $expected = ((Get-Content -LiteralPath $sidecar -Raw).Trim() -split '\s+')[0]
    if ((Get-FileHash -LiteralPath $Package -Algorithm SHA256).Hash -ne $expected) { throw 'zip sha256 mismatch' }
  }

  Add-Type -AssemblyName System.IO.Compression.FileSystem
  $allowed = @('simo.exe', 'manifest.json', 'start.ps1', 'start.cmd', 'README.md', 'README.txt', 'config.example.json', 'VERSION.txt')
  $files = @{}
  $archive = [System.IO.Compression.ZipFile]::OpenRead($Package)
  try {
    foreach ($entry in $archive.Entries) {
      $name = $entry.FullName
      if ($name -notin $allowed -or $files.ContainsKey($name)) { throw "unexpected or repeated package entry: $name" }
      $file = Join-Path $Stage $name
      [System.IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $file)
      $files[$name] = $file
    }
  } finally {
    $archive.Dispose()
  }

  if (-not $files.ContainsKey('manifest.json') -or -not $files.ContainsKey('simo.exe')) { throw 'manifest.json or simo.exe missing in package' }
  $manifest = Get-Content -LiteralPath $files['manifest.json'] -Raw | ConvertFrom-Json
  if ([string]$manifest.version -notmatch '^[A-Za-z0-9][0-9A-Za-z._-]{0,63}$') { throw 'package has an invalid version identifier' }
  if ($manifest.platform -ne 'windows-amd64' -and ($manifest.os -ne 'windows' -or $manifest.arch -notin @('amd64', 'arm64', '386'))) {
    throw 'package does not identify a supported Windows executable'
  }

  $hashes = @{}
  foreach ($record in @($manifest.files)) {
    $name = [string]$record.path
    if (-not $name -or $name -eq 'manifest.json' -or -not $files.ContainsKey($name) -or $hashes.ContainsKey($name)) {
      throw "invalid or repeated manifest file: $name"
    }
    $length = if ($null -ne $record.size) { $record.size } else { $record.bytes }
    $item = Get-Item -LiteralPath $files[$name]
    $hash = (Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash
    if ($null -eq $length -or $item.Length -ne $length -or $hash -ne [string]$record.sha256) { throw "file size or sha256 mismatch: $name" }
    $hashes[$name] = $hash
  }
  if ($hashes.Count -ne ($files.Count - 1) -or $hashes['simo.exe'] -ne [string]$manifest.exeSha256) {
    throw 'package file list or simo.exe sha256 does not match manifest'
  }

  foreach ($name in @('start.ps1', 'start.cmd')) {
    if ($files.ContainsKey($name)) { Remove-Item -LiteralPath $files[$name] }
  }
  Move-Item -LiteralPath $files['manifest.json'] -Destination (Join-Path $Stage 'package-manifest.json')
  Copy-Item -LiteralPath (Get-SimoPortableLauncher) -Destination (Join-Path $Stage 'start.ps1')
  return $manifest
}
