param(
  [Parameter(Mandatory)][string]$OutDir,
  [string]$PriorRevision = '47874f14c7b7a71defbda555c12dcb594aa3ec5c'
)

$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
$env:SIMO_PYTHON = (Get-Command python -ErrorAction Stop).Source
$root = (Get-Location).Path
$out = (Resolve-Path -LiteralPath $OutDir).Path
$proof = Join-Path $out 'native'
New-Item -ItemType Directory $proof | Out-Null

$build = Get-Content (Join-Path $out 'build.json') -Raw | ConvertFrom-Json
$old = git rev-parse --verify "$PriorRevision^{commit}"
$previous = Join-Path $out 'previous-source'
$previousExe = Join-Path $out 'previous-simo.exe'
$oldVersion = $old.Substring(0, 12)
$newVersion = $build.version
$packages = Join-Path $proof 'packages'
$installed = Join-Path $proof 'install'
$data = Join-Path $proof 'data'
$freshInstall = Join-Path $proof 'fresh-install'
$freshData = Join-Path $proof 'fresh-data'
$serviceData = Join-Path $proof 'package-service-data'
$port = 39481
$freshPort = 39482
$servicePort = 39483
$base = "http://127.0.0.1:$port"
$serviceBase = "http://127.0.0.1:$servicePort"
$packageService = $null

function Read-Pointer($installDirectory) {
  Get-Content (Join-Path $installDirectory 'current.json') -Raw | ConvertFrom-Json
}

function Wait-Ready($url) {
  $wait = [System.Diagnostics.Stopwatch]::StartNew()
  $lastError = 'server is not ready'
  while ($wait.Elapsed.TotalSeconds -lt 15) {
    try {
      if ((Invoke-RestMethod "$url/api/health" -TimeoutSec 2).ready) { return }
    } catch {
      $lastError = $_.Exception.Message
    }
    Start-Sleep -Milliseconds 250
  }
  throw "The native executable did not become ready at $url ($lastError)"
}

function Start-Installed($directory, $dataDirectory, $listenPort) {
  $state = Read-Pointer $directory
  & (Join-Path $state.appDir 'start.ps1') -DataDir $dataDirectory -Listen "127.0.0.1:$listenPort" -Background -Model mock
  if ($LASTEXITCODE -ne 0) { throw "The installed launcher exited with code $LASTEXITCODE" }
  Wait-Ready "http://127.0.0.1:$listenPort"
  return $state
}

function Stop-Installed($directory, $dataDirectory) {
  if (Test-Path (Join-Path $directory 'current.json')) {
    $state = Read-Pointer $directory
    & (Join-Path $state.appDir 'start.ps1') -DataDir $dataDirectory -Stop
    if ($LASTEXITCODE -ne 0) { throw "The installed launcher failed to stop its service (exit $LASTEXITCODE)" }
  }
}

function Invoke-CapturedLauncher($launcher, $arguments, $operation) {
  $start = [System.Diagnostics.ProcessStartInfo]::new()
  $start.FileName = (Get-Command powershell -ErrorAction Stop).Source
  $start.UseShellExecute = $false
  $start.RedirectStandardOutput = $true
  $start.RedirectStandardError = $true
  foreach ($argument in (@('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', $launcher) + $arguments)) {
    $start.ArgumentList.Add($argument)
  }
  $elapsed = [System.Diagnostics.Stopwatch]::StartNew()
  $process = [System.Diagnostics.Process]::Start($start)
  try {
    $stdout = $process.StandardOutput.ReadToEndAsync()
    $stderr = $process.StandardError.ReadToEndAsync()
    if (-not $process.WaitForExit(25000)) { throw "Captured launcher did not exit: $operation" }
    if (-not [System.Threading.Tasks.Task]::WaitAll([System.Threading.Tasks.Task[]]@($stdout, $stderr), 5000)) {
      throw "Captured launcher exited but its stdout/stderr pipe did not reach EOF: $operation"
    }
    $stdout.Result | Set-Content -LiteralPath (Join-Path $proof "portable-$operation.stdout.log")
    $stderr.Result | Set-Content -LiteralPath (Join-Path $proof "portable-$operation.stderr.log")
    if ($process.ExitCode -ne 0) { throw "Captured launcher failed: $operation ($($process.ExitCode))" }
    return [ordered]@{ operation = $operation; exitCode = $process.ExitCode; bothPipesReachedEOF = $true; elapsedMs = $elapsed.ElapsedMilliseconds }
  } finally {
    if (-not $process.HasExited) { $process.Kill() }
    $process.Dispose()
  }
}

function Verify-Binary($state, $expectedVersion, $expectedHash, $expectedCLI) {
  $exe = Join-Path $state.appDir 'simo.exe'
  $digest = (Get-FileHash -LiteralPath $exe -Algorithm SHA256).Hash.ToLowerInvariant()
  $version = & $exe version
  if ($state.version -ne $expectedVersion -or $version -ne $expectedCLI -or $digest -ne $expectedHash) {
    throw "Native installed identity mismatch for $expectedVersion ($version, $digest)"
  }
  return $version
}

Start-Transcript -Path (Join-Path $proof 'portable.log')
try {
  Write-Host "Building prior revision $old on the native Windows runner"
  git worktree add --detach $previous $old
  $oldLock = Join-Path $previous 'frontend/pnpm-lock.yaml'
  $currentLock = Join-Path $root 'frontend/pnpm-lock.yaml'
  if ((Get-FileHash $oldLock).Hash -ne (Get-FileHash $currentLock).Hash) {
    Push-Location (Join-Path $previous 'frontend')
    try { pnpm install --frozen-lockfile } finally { Pop-Location }
  } else {
    New-Item -ItemType Junction -Path (Join-Path $previous 'frontend/node_modules') -Target (Join-Path $root 'frontend/node_modules') | Out-Null
  }
  node (Join-Path $previous 'frontend/build.mjs')
  $embed = Join-Path $previous 'backend/internal/webui/dist'
  New-Item -ItemType Directory -Force $embed | Out-Null
  Copy-Item (Join-Path $previous 'frontend/dist/*') $embed -Recurse -Force
  Push-Location (Join-Path $previous 'backend')
  try { go build -o $previousExe ./cmd/simo } finally { Pop-Location }
  $previousHash = (Get-FileHash $previousExe -Algorithm SHA256).Hash.ToLowerInvariant()
  $previousCLI = & $previousExe version
  if ($previousCLI -notmatch '^simo [A-Za-z0-9._-]+$') { throw 'The verified prior executable did not report its version' }
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/package.ps1 -SkipBuild -Exe $previousExe -Version $oldVersion -OutDir $packages

  Write-Host "Downloading $newVersion from the candidate's native package API"
  $previousHome = $env:SIMO_HOME
  try {
    $env:SIMO_HOME = $serviceData
    $packageService = Start-Process -FilePath $build.binary -ArgumentList @('serve', '-addr', "127.0.0.1:$servicePort", '-model', 'mock') `
      -RedirectStandardOutput (Join-Path $proof 'portable-service.stdout.log') -RedirectStandardError (Join-Path $proof 'portable-service.stderr.log') -PassThru
  } finally {
    $env:SIMO_HOME = $previousHome
  }
  Wait-Ready $serviceBase
  $package = (Invoke-RestMethod "$serviceBase/api/system/package" -TimeoutSec 15).package
  if (-not $package.available -or $package.version -ne $newVersion -or $package.os -ne 'windows' -or $package.arch -ne 'amd64' -or
      $package.downloadUrl -ne '/api/system/package/download' -or $package.filename -ne "simo-$newVersion-windows-amd64.zip") {
    throw 'The product did not advertise the exact native Windows package for this revision'
  }
  $newPackagePath = Join-Path $packages $package.filename
  $zip = Invoke-WebRequest ($serviceBase + $package.downloadUrl) -TimeoutSec 45 -OutFile $newPackagePath -PassThru
  if ($zip.StatusCode -ne 200 -or $zip.Headers['Content-Type'] -notcontains 'application/zip' -or
      ($zip.Headers['Content-Disposition'] -join '') -ne ('attachment; filename="' + $package.filename + '"')) {
    throw 'Unexpected product download status or headers'
  }
  $zipHash = (Get-FileHash -LiteralPath $newPackagePath -Algorithm SHA256).Hash.ToLowerInvariant()
  "$zipHash  $($package.filename)" | Set-Content -Encoding ascii -LiteralPath ($newPackagePath + '.sha256')
  $extracted = Join-Path $proof 'verified-archive'
  Expand-Archive -LiteralPath $newPackagePath -DestinationPath $extracted
  $manifest = Get-Content (Join-Path $extracted 'manifest.json') -Raw | ConvertFrom-Json
  if ($manifest.version -ne $build.version -or $manifest.os -ne 'windows' -or $manifest.arch -ne 'amd64' -or
      $manifest.exeSha256 -ne $build.sha256) { throw 'Product ZIP manifest identity mismatch' }
  if (Compare-Object @('README.txt', 'config.example.json', 'simo.exe', 'start.cmd') @($manifest.files.path)) { throw 'Unexpected product ZIP manifest paths' }
  foreach ($entry in $manifest.files) {
    $path = Join-Path $extracted $entry.path
    if ((Get-Item -LiteralPath $path).Length -ne $entry.size -or
        (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) {
      throw "Downloaded archive checksum mismatch for $($entry.path)"
    }
  }
  $manifest | ConvertTo-Json -Depth 6 | Set-Content (Join-Path $proof 'portable-manifest.json')

  Write-Host "Installing the unmodified product download into a fresh directory"
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/install.ps1 -Package $newPackagePath -InstallDir $freshInstall -DataDir $freshData -Port $freshPort
  $freshState = Read-Pointer $freshInstall
  $freshLauncher = Join-Path $freshState.appDir 'start.ps1'
  $captureStart = Invoke-CapturedLauncher $freshLauncher @('-DataDir', $freshData, '-Listen', "127.0.0.1:$freshPort", '-Background', '-Model', 'mock') 'start-captured'
  Wait-Ready "http://127.0.0.1:$freshPort"
  $instance = Get-Content (Join-Path $freshData '.simo-instance.json') -Raw | ConvertFrom-Json
  $nativeProcess = Get-Process -Id ([int]$instance.pid)
  $nativePath = $nativeProcess.Path
  if ($nativePath -ne (Join-Path $freshState.appDir 'simo.exe') -or $nativePath -ne $instance.exe) {
    throw 'The PID recorded after redirected start does not belong to the installed executable'
  }
  $freshVersion = Verify-Binary $freshState $newVersion $build.sha256 "simo $newVersion"
  $captureStop = Invoke-CapturedLauncher $freshLauncher @('-DataDir', $freshData, '-Stop') 'stop-captured'
  if (Get-Process -Id ([int]$instance.pid) -ErrorAction SilentlyContinue) { throw 'The redirected stop did not exit its recorded process' }

  Write-Host "Creating native session data on the installed prior revision $oldVersion"
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/install.ps1 -Package (Join-Path $packages "simo-$oldVersion-win-x64.zip") -InstallDir $installed -DataDir $data -Port $port
  $oldState = Start-Installed $installed $data $port
  Verify-Binary $oldState $oldVersion $previousHash $previousCLI | Out-Null
  $marker = "Windows native acceptance $newVersion"
  Invoke-RestMethod "$base/api/chat" -TimeoutSec 15 -Method Post -ContentType 'application/json' -Body (@{ sessionId = 'main'; text = $marker } | ConvertTo-Json) | Out-Null
  if ((Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -notcontains $marker) { throw 'The prior installation did not persist the test message' }

  Write-Host "Upgrading the native installation using the exact downloaded bytes"
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/upgrade.ps1 -Package $newPackagePath -InstallDir $installed
  $newState = Start-Installed $installed $data $port
  $upgradedVersion = Verify-Binary $newState $newVersion $build.sha256 "simo $newVersion"
  $upgraded = (Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -contains $marker
  if (-not $upgraded) { throw 'The installed candidate lost the earlier native session message' }

  Write-Host "Rolling back to $oldVersion and verifying the same session message"
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/upgrade.ps1 -Rollback -InstallDir $installed
  $rolledBack = Start-Installed $installed $data $port
  $rollbackVersion = Verify-Binary $rolledBack $oldVersion $previousHash $previousCLI
  $restored = (Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -contains $marker
  if (-not $restored) { throw 'Native rollback lost the earlier session message' }

  [ordered]@{
    revision = $build.sourceHead; priorRevision = $old; os = 'Windows'; downloadURL = $package.downloadUrl;
    downloadedFilename = $package.filename; downloadedSHA256 = $zipHash; installedBinarySHA256 = $build.sha256;
    freshVersionCommand = $freshVersion; upgradedVersionCommand = $upgradedVersion; rollbackVersionCommand = $rollbackVersion;
    freshVersion = $freshState.version; upgradedVersion = $newState.version; rollbackVersion = $rolledBack.version;
    priorMessageSurvivedUpgrade = $upgraded; priorMessageSurvivedRollback = $restored;
    capturedStart = $captureStart; capturedStop = $captureStop; capturedServicePID = $instance.pid; capturedServiceExecutable = $nativePath;
  } | ConvertTo-Json | Set-Content (Join-Path $proof 'portable.json')
} finally {
  try {
    if ($packageService -and -not $packageService.HasExited) {
      $packageService.Kill()
      if (-not $packageService.WaitForExit(5000)) { throw 'The isolated package service did not exit' }
    }
    Stop-Installed $freshInstall $freshData
    Stop-Installed $installed $data
  } finally {
    Stop-Transcript
  }
}
