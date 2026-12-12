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
$legacyHardcodedVersion = $old -eq '47874f14c7b7a71defbda555c12dcb594aa3ec5c'
$oldVersion = if ($legacyHardcodedVersion) { 'm1' } else { $old.Substring(0, 12) }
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

function Verify-WorkspaceMarker($file, $expectedHash) {
  if (-not (Test-Path -LiteralPath $file) -or (Get-FileHash -LiteralPath $file -Algorithm SHA256).Hash.ToLowerInvariant() -ne $expectedHash) {
    throw 'The original workspace file was not preserved'
  }
}

Start-Transcript -Path (Join-Path $proof 'portable.log')
try {
  if ((git rev-parse HEAD) -ne $build.sourceHead) { throw 'The maintenance files must come from the tested source revision' }
  New-Item -ItemType Directory -Path $packages | Out-Null
  $tools = Join-Path $proof 'maintenance'
  $toolsFilename = "simo-$newVersion-windows-tools.zip"
  $toolsZip = Join-Path $packages $toolsFilename
  $toolFiles = @(
    'LICENSE', 'start.ps1', 'deploy/INSTALL.md', 'deploy/install.ps1', 'deploy/upgrade.ps1',
    'deploy/backup.ps1', 'deploy/restore.ps1', 'deploy/portable-package.ps1'
  )
  git -c core.autocrlf=false -c core.eol=lf archive --format=zip "--output=$toolsZip" $build.sourceHead -- $toolFiles
  $toolsHash = (Get-FileHash -LiteralPath $toolsZip -Algorithm SHA256).Hash.ToLowerInvariant()
  "$toolsHash  $toolsFilename" | Set-Content -LiteralPath ($toolsZip + '.sha256') -Encoding ascii
  Expand-Archive -LiteralPath $toolsZip -DestinationPath $tools
  $extractedToolFiles = @(Get-ChildItem -LiteralPath $tools -Recurse -File | ForEach-Object {
    $_.FullName.Substring($tools.Length + 1).Replace([IO.Path]::DirectorySeparatorChar, [char]'/')
  })
  if (Compare-Object $toolFiles $extractedToolFiles) { throw 'The maintenance ZIP file list differs from the release allowlist' }
  foreach ($entry in $toolFiles) {
    $sourceBlob = git rev-parse --verify "$($build.sourceHead):$entry"
    $extractedBlob = git hash-object --no-filters -- (Join-Path $tools $entry)
    if ($sourceBlob -ne $extractedBlob) { throw "Maintenance package byte mismatch for $entry" }
  }
  $installScript = Join-Path $tools 'deploy/install.ps1'
  $upgradeScript = Join-Path $tools 'deploy/upgrade.ps1'
  $restoreScript = Join-Path $tools 'deploy/restore.ps1'

  Write-Host "Building prior revision $old on the native Windows runner"
  git worktree add --detach $previous $old
  if ((git -C $previous rev-parse HEAD) -ne $old) { throw 'The rollback checkout does not match its recorded source' }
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
  $goArgs = @('build', '-buildvcs=true')
  # The verified historical program predates the linkable Version variable.
  if (-not $legacyHardcodedVersion) { $goArgs += @('-ldflags', "-X simo/internal/platform/system.Version=$oldVersion") }
  $goArgs += @('-o', $previousExe, './cmd/simo')
  Push-Location (Join-Path $previous 'backend')
  try { go @goArgs } finally { Pop-Location }
  if (-not ((go version -m $previousExe) -match ('^\s*build\s+vcs\.revision=' + [regex]::Escape($old) + '\s*$'))) {
    throw 'The rollback binary does not record the expected Git revision'
  }
  $previousHash = (Get-FileHash $previousExe -Algorithm SHA256).Hash.ToLowerInvariant()
  $previousCLI = & $previousExe version
  if ($previousCLI -ne "simo $oldVersion") { throw "The prior executable differs from its recorded version: $previousCLI" }
  & powershell -NoProfile -ExecutionPolicy Bypass -File deploy/package.ps1 -SkipBuild -Exe $previousExe -Version $oldVersion -OutDir $packages
  $priorPackage = Join-Path $packages "simo-$oldVersion-win-x64.zip"
  $priorZipHash = (Get-FileHash -LiteralPath $priorPackage -Algorithm SHA256).Hash.ToLowerInvariant()
  $priorExtracted = Join-Path $proof 'verified-rollback-archive'
  Expand-Archive -LiteralPath $priorPackage -DestinationPath $priorExtracted
  $priorManifest = Get-Content -LiteralPath (Join-Path $priorExtracted 'manifest.json') -Raw | ConvertFrom-Json
  if ($priorManifest.version -ne $oldVersion -or $priorManifest.exeSha256 -ne $previousHash) {
    throw 'The rollback archive does not match the previously built program'
  }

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
  & powershell -NoProfile -ExecutionPolicy Bypass -File $installScript -Package $newPackagePath -InstallDir $freshInstall -DataDir $freshData -Port $freshPort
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
  & powershell -NoProfile -ExecutionPolicy Bypass -File $installScript -Package $priorPackage -InstallDir $installed -DataDir $data -Port $port
  $oldState = Start-Installed $installed $data $port
  Verify-Binary $oldState $oldVersion $previousHash $previousCLI | Out-Null
  $marker = "Windows native acceptance $newVersion"
  Invoke-RestMethod "$base/api/chat" -TimeoutSec 15 -Method Post -ContentType 'application/json' -Body (@{ sessionId = 'main'; text = $marker } | ConvertTo-Json) | Out-Null
  if ((Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -notcontains $marker) { throw 'The prior installation did not persist the test message' }
  $workspaceFile = Join-Path $data 'workspace/acceptance-rollback.txt'
  [IO.File]::WriteAllText($workspaceFile, $marker)
  $workspaceHash = (Get-FileHash -LiteralPath $workspaceFile -Algorithm SHA256).Hash.ToLowerInvariant()

  Write-Host "Upgrading the native installation using the exact downloaded bytes"
  & powershell -NoProfile -ExecutionPolicy Bypass -File $upgradeScript -Package $newPackagePath -InstallDir $installed
  $newState = Start-Installed $installed $data $port
  $upgradedVersion = Verify-Binary $newState $newVersion $build.sha256 "simo $newVersion"
  $upgraded = (Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -contains $marker
  if (-not $upgraded) { throw 'The installed candidate lost the earlier native session message' }
  Verify-WorkspaceMarker $workspaceFile $workspaceHash

  $latestMarker = "Native post-upgrade rollback check $newVersion"
  Invoke-RestMethod "$base/api/chat" -TimeoutSec 15 -Method Post -ContentType 'application/json' -Body (@{ sessionId = 'main'; text = $latestMarker } | ConvertTo-Json) | Out-Null
  if ((Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -notcontains $latestMarker) { throw 'The candidate did not persist the post-upgrade message' }

  $rollbackPointer = Get-Content (Join-Path $installed 'previous.json') -Raw | ConvertFrom-Json
  if ($rollbackPointer.version -ne $oldVersion -or $rollbackPointer.appDir -ne $oldState.appDir -or -not $rollbackPointer.backup) {
    throw 'The recorded rollback pointer does not identify the original installation and backup'
  }
  $backupFilename = "simo-$newVersion-windows-rehearsal-backup.zip"
  $rehearsalBackup = Join-Path $packages $backupFilename
  Copy-Item -LiteralPath $rollbackPointer.backup -Destination $rehearsalBackup
  $backupHash = (Get-FileHash -LiteralPath $rehearsalBackup -Algorithm SHA256).Hash.ToLowerInvariant()
  "$backupHash  $backupFilename" | Set-Content -LiteralPath ($rehearsalBackup + '.sha256') -Encoding ascii
  & powershell -NoProfile -ExecutionPolicy Bypass -File $restoreScript -Backup $rehearsalBackup -VerifyOnly

  Write-Host "Rolling back to $oldVersion and verifying the same session message"
  & powershell -NoProfile -ExecutionPolicy Bypass -File $upgradeScript -Rollback -InstallDir $installed
  $rolledBack = Start-Installed $installed $data $port
  $rollbackVersion = Verify-Binary $rolledBack $oldVersion $previousHash $previousCLI
  $restoredMessages = (Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text
  $restored = $restoredMessages -contains $marker
  if (-not $restored) { throw 'Native rollback lost the earlier session message' }
  if ($restoredMessages -contains $latestMarker) { throw 'Native rollback did not restore the actual pre-upgrade data snapshot' }
  Verify-WorkspaceMarker $workspaceFile $workspaceHash

  $faultListener = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, 0)
  $faultListener.ExclusiveAddressUse = $true
  $faultListener.Start()
  $faultPort = $faultListener.LocalEndpoint.Port
  try {
    $PSNativeCommandUseErrorActionPreference = $false
    $failedUpgrade = & powershell -NoProfile -ExecutionPolicy Bypass -File $upgradeScript -Package $newPackagePath -InstallDir $installed -Port $faultPort 2>&1 | Out-String
    $failedUpgradeExit = $LASTEXITCODE
  } finally {
    $PSNativeCommandUseErrorActionPreference = $true
    $faultListener.Stop()
  }
  Write-Host $failedUpgrade
  if ($failedUpgradeExit -ne 1 -or $failedUpgrade -notmatch 'smoke test FAILED' -or
      $failedUpgrade -notmatch 'data restored from backup and current version remains') {
    throw 'A busy loopback port did not trigger the documented automatic rollback'
  }
  $afterFailedUpgrade = Start-Installed $installed $data $port
  Verify-Binary $afterFailedUpgrade $oldVersion $previousHash $previousCLI | Out-Null
  if ((Invoke-RestMethod "$base/api/sessions/main/messages" -TimeoutSec 15).messages.text -notcontains $marker) {
    throw 'Automatic rollback lost the persisted earlier session message'
  }
  Verify-WorkspaceMarker $workspaceFile $workspaceHash

  [ordered]@{
    revision = $build.sourceHead; priorRevision = $old; os = 'Windows'; downloadURL = $package.downloadUrl;
    downloadedFilename = $package.filename; downloadedSHA256 = $zipHash; installedBinarySHA256 = $build.sha256;
    maintenanceFilename = $toolsFilename; maintenanceSHA256 = $toolsHash; maintenanceFiles = $toolFiles;
    rollbackPackageFilename = (Split-Path -Leaf $priorPackage); rollbackPackageSHA256 = $priorZipHash;
    priorVersionCommand = $previousCLI; priorBinarySHA256 = $previousHash; priorPackageVersion = $priorManifest.version;
    rehearsalBackupFilename = $backupFilename; rehearsalBackupSHA256 = $backupHash;
    freshVersionCommand = $freshVersion; upgradedVersionCommand = $upgradedVersion; rollbackVersionCommand = $rollbackVersion;
    freshVersion = $freshState.version; upgradedVersion = $newState.version; rollbackVersion = $rolledBack.version;
    priorMessageSurvivedUpgrade = $upgraded; priorMessageSurvivedRollback = $restored;
    postUpgradeMessageAbsentAfterRollback = $true;
    priorWorkspaceFileSHA256 = $workspaceHash; priorWorkspaceFileSurvivedUpgradeAndBothRollbacks = $true;
    automaticRollback = [ordered]@{ exitCode = $failedUpgradeExit; faultPort = $faultPort; version = $afterFailedUpgrade.version; priorMessagePreserved = $true };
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
