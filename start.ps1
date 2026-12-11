# Simo one-click launcher (Windows PowerShell 5.1+ / PowerShell 7)
#
# What it does:
#   - resolves simo.exe next to this script (or in .\backend\, .\bin\)
#   - single-instance lock per data directory (state file + exclusive file lock)
#   - port-in-use detection (distinguishes an existing Simo from another program)
#   - starts the server, then polls /api/health until ready
#   - on failure: stops only the process it started, prints the log tail, exits non-zero
#   - writes logs to <DataDir>\logs\ and an instance state file <DataDir>\.simo-instance.json
#   - -Stop stops only the instance recorded in this data directory (never kills unrelated agents)
#
# Usage:
#   .\start.ps1                          # real model, data in .\data, http://127.0.0.1:8787
#   .\start.ps1 -Model mock              # offline mock mode
#   .\start.ps1 -Listen 127.0.0.1:18917 -DataDir C:\Temp\simodata -Background
#   .\start.ps1 -Stop -DataDir C:\Temp\simodata
#   .\start.ps1 -OpenBrowser
#
# Exit codes: 0 ok / 1 start or health failure / 2 already running / 3 port conflict / 4 bad args
# NOTE: keep this file ASCII-only (Windows PowerShell 5.1 misreads UTF-8 without BOM).

param(
  [string]$Listen = '127.0.0.1:8787',
  [ValidateSet('auto', 'real', 'mock')]
  [string]$Model = 'auto',
  [string]$DataDir = '',
  [string]$Exe = '',
  [switch]$Background,
  [switch]$Stop,
  [switch]$OpenBrowser,
  [int]$HealthTimeoutSec = 60,
  [string]$LogDir = ''
)

$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $MyInvocation.MyCommand.Path
if (-not $DataDir) { $DataDir = Join-Path $root 'data' }
$DataDir = [System.IO.Path]::GetFullPath($DataDir)
$statePath = Join-Path $DataDir '.simo-instance.json'
$lockPath = Join-Path $DataDir '.start.lock'
if (-not $LogDir) { $LogDir = Join-Path $DataDir 'logs' }
$LogDir = [System.IO.Path]::GetFullPath($LogDir)

function Resolve-SimoExe {
  param([string]$Path)
  if ($Path) {
    if (Test-Path $Path) { return [System.IO.Path]::GetFullPath($Path) }
    throw "simo.exe not found: $Path"
  }
  foreach ($candidate in @(
      (Join-Path $root 'simo.exe'),
      (Join-Path $root 'backend\simo.exe'),
      (Join-Path $root 'bin\simo.exe')
    )) {
    if (Test-Path $candidate) { return [System.IO.Path]::GetFullPath($candidate) }
  }
  throw "simo.exe not found next to start.ps1 (looked: .\simo.exe, .\backend\simo.exe, .\bin\simo.exe). Pass -Exe <path>."
}

function Get-ListenHostPort {
  param([string]$Addr)
  if ($Addr -match '^\[(.+)\]:(\d+)$') { return @{ Host = $Matches[1]; Port = [int]$Matches[2] } }
  if ($Addr -match '^([^:]+):(\d+)$') { return @{ Host = $Matches[1]; Port = [int]$Matches[2] } }
  throw "invalid -Listen '$Addr' (expected host:port, e.g. 127.0.0.1:8787)"
}

function Test-SimoHealth {
  param([string]$HostName, [int]$Port, [int]$TimeoutSec = 2)
  $probeHost = if ($HostName -eq '0.0.0.0' -or $HostName -eq '::') { '127.0.0.1' } else { $HostName }
  try {
    $resp = Invoke-WebRequest -Uri ("http://" + $probeHost + ":" + $Port + "/api/health") -UseBasicParsing -TimeoutSec $TimeoutSec
    if ($resp.StatusCode -eq 200) { return $true }
  } catch { }
  return $false
}

function Get-PortOwnerPid {
  param([int]$Port)
  try {
    $conn = Get-NetTCPConnection -LocalPort $Port -State Listen -ErrorAction Stop | Select-Object -First 1
    if ($conn) { return [int]$conn.OwningProcess }
  } catch { }
  return 0
}

function Read-StateFile {
  if (-not (Test-Path $statePath)) { return $null }
  try { return (Get-Content $statePath -Raw | ConvertFrom-Json) } catch { return $null }
}

function Start-SimoProcess {
  param([string]$Path, [string[]]$Arguments, [string]$Directory, [string]$OutputLog, [string]$ErrorLog)
  if (-not ('SimoWindowsProcess' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;
using System.Text;
using Microsoft.Win32.SafeHandles;

public static class SimoWindowsProcess
{
    private const uint StartWithStandardHandles = 0x00000100;
    private const uint ExtendedStartupInfo = 0x00080000;
    private const uint CreateNoWindow = 0x08000000;
    private const uint ShareReadWriteDelete = 0x00000007;
    private const uint NormalFileAttributes = 0x00000080;
    private static readonly IntPtr HandleListAttribute = new IntPtr(0x00020002);

    [StructLayout(LayoutKind.Sequential)]
    private struct SecurityAttributes
    {
        public int Length;
        public IntPtr Descriptor;
        [MarshalAs(UnmanagedType.Bool)] public bool Inherit;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct StartupInfo
    {
        public int Size;
        public IntPtr Reserved, Desktop, Title;
        public uint X, Y, XSize, YSize, XCountChars, YCountChars, FillAttribute, Flags;
        public ushort ShowWindow, ReservedLength;
        public IntPtr ReservedBuffer, Input, Output, Error;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct StartupInfoEx
    {
        public StartupInfo Info;
        public IntPtr Attributes;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct ProcessInfo
    {
        public IntPtr Process, Thread;
        public int ProcessId, ThreadId;
    }

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    private static extern SafeFileHandle CreateFileW(string path, uint access, uint share,
        ref SecurityAttributes security, uint creation, uint flags, IntPtr template);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool InitializeProcThreadAttributeList(IntPtr attributes, int count, int flags, ref IntPtr size);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool UpdateProcThreadAttribute(IntPtr attributes, uint flags, IntPtr attribute,
        IntPtr value, IntPtr size, IntPtr previousValue, IntPtr returnSize);

    [DllImport("kernel32.dll")]
    private static extern void DeleteProcThreadAttributeList(IntPtr attributes);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    private static extern bool CreateProcessW(string executable, StringBuilder commandLine, IntPtr processAttributes,
        IntPtr threadAttributes, bool inheritHandles, uint flags, IntPtr environment, string directory,
        ref StartupInfoEx startup, out ProcessInfo process);

    [DllImport("kernel32.dll")]
    private static extern bool CloseHandle(IntPtr handle);

    [DllImport("kernel32.dll")]
    private static extern bool TerminateProcess(IntPtr process, uint exitCode);

    public static Process Start(string executable, string[] args, string directory, string stdout, string stderr)
    {
        using (var input = OpenStream("NUL", 0x80000000, 3)) // GENERIC_READ, OPEN_EXISTING
        using (var output = OpenStream(stdout, 0x40000000, 2)) // GENERIC_WRITE, CREATE_ALWAYS
        using (var error = OpenStream(stderr, 0x40000000, 2))
        {
            return StartWithStreams(executable, args, directory, input, output, error);
        }
    }

    private static SafeFileHandle OpenStream(string path, uint access, uint disposition)
    {
        var security = new SecurityAttributes { Length = Marshal.SizeOf(typeof(SecurityAttributes)), Inherit = true };
        var handle = CreateFileW(path, access, ShareReadWriteDelete, ref security, disposition, NormalFileAttributes, IntPtr.Zero);
        if (handle.IsInvalid)
            throw new Win32Exception(Marshal.GetLastWin32Error(), "Unable to open process stream " + path);
        return handle;
    }

    private static Process StartWithStreams(string executable, string[] args, string directory,
        SafeFileHandle input, SafeFileHandle output, SafeFileHandle error)
    {
        var size = IntPtr.Zero;
        InitializeProcThreadAttributeList(IntPtr.Zero, 1, 0, ref size);
        if (size == IntPtr.Zero)
            throw new Win32Exception(Marshal.GetLastWin32Error());

        var startup = new StartupInfoEx();
        startup.Info.Size = Marshal.SizeOf(typeof(StartupInfoEx));
        startup.Info.Flags = StartWithStandardHandles;
        startup.Info.Input = input.DangerousGetHandle();
        startup.Info.Output = output.DangerousGetHandle();
        startup.Info.Error = error.DangerousGetHandle();
        startup.Attributes = Marshal.AllocHGlobal(size);
        var handles = IntPtr.Zero;
        var initialized = false;
        try
        {
            initialized = InitializeProcThreadAttributeList(startup.Attributes, 1, 0, ref size);
            if (!initialized)
                throw new Win32Exception(Marshal.GetLastWin32Error());
            handles = Marshal.AllocHGlobal(3 * IntPtr.Size);
            Marshal.WriteIntPtr(handles, 0, startup.Info.Input);
            Marshal.WriteIntPtr(handles, IntPtr.Size, startup.Info.Output);
            Marshal.WriteIntPtr(handles, 2 * IntPtr.Size, startup.Info.Error);
            // Do not inherit the outer shell's redirected streams or other handles.
            if (!UpdateProcThreadAttribute(startup.Attributes, 0, HandleListAttribute, handles,
                new IntPtr(3 * IntPtr.Size), IntPtr.Zero, IntPtr.Zero))
                throw new Win32Exception(Marshal.GetLastWin32Error());

            var command = new StringBuilder(Quote(executable));
            foreach (var arg in args)
                command.Append(' ').Append(Quote(arg));
            ProcessInfo info;
            if (!CreateProcessW(executable, command, IntPtr.Zero, IntPtr.Zero, true,
                ExtendedStartupInfo | CreateNoWindow, IntPtr.Zero, directory, ref startup, out info))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            try
            {
                var process = Process.GetProcessById(info.ProcessId);
                if (process.Handle == IntPtr.Zero)
                    throw new InvalidOperationException("Could not keep the Simo process handle.");
                return process;
            }
            catch
            {
                TerminateProcess(info.Process, 1);
                throw;
            }
            finally
            {
                CloseHandle(info.Thread);
                CloseHandle(info.Process);
            }
        }
        finally
        {
            if (initialized)
                DeleteProcThreadAttributeList(startup.Attributes);
            Marshal.FreeHGlobal(handles);
            Marshal.FreeHGlobal(startup.Attributes);
        }
    }

    private static string Quote(string value)
    {
        var quoted = new StringBuilder("\"");
        var slashes = 0;
        foreach (var c in value)
        {
            if (c == '\\')
            {
                slashes++;
                continue;
            }
            quoted.Append('\\', c == '"' ? 2 * slashes + 1 : slashes);
            quoted.Append(c);
            slashes = 0;
        }
        return quoted.Append('\\', 2 * slashes).Append('"').ToString();
    }
}
'@
  }
  return [SimoWindowsProcess]::Start($Path, $Arguments, $Directory, $OutputLog, $ErrorLog)
}

function Show-SimoLogTail {
  foreach ($file in @($errLog, $outLog)) {
    if (Test-Path -LiteralPath $file) {
      $tail = (Get-Content -LiteralPath $file -Tail 20 -ErrorAction SilentlyContinue) -join [Environment]::NewLine
      if ($tail) { Write-Host ("--- " + (Split-Path -Leaf $file) + " (tail) ---"); Write-Host $tail }
    }
  }
}

# ---------------------------------------------------------------- -Stop
if ($Stop) {
  $state = Read-StateFile
  if (-not $state) {
    if (Test-Path -LiteralPath $statePath) {
      Write-Host "[start] instance record is unreadable: $statePath"
      exit 4
    }
    Write-Host "[start] no recorded instance for data dir: $DataDir"
    exit 0
  }
  $pidFromState = 0
  if (-not [int]::TryParse([string]$state.pid, [ref]$pidFromState) -or $pidFromState -le 0) {
    Write-Host "[start] invalid process id in instance record: $statePath"
    exit 4
  }
  $proc = Get-Process -Id $pidFromState -ErrorAction SilentlyContinue
  if (-not $proc) {
    Write-Host "[start] recorded process $($state.pid) is not running; state file kept at $statePath"
    exit 0
  }
  try {
    $procPath = [System.IO.Path]::GetFullPath($proc.Path)
    $recordedExe = [System.IO.Path]::GetFullPath([string]$state.exe)
    $actualStart = $proc.StartTime.ToUniversalTime()
    if ($state.processStartedTicks) {
      $sameStart = [string]$actualStart.Ticks -eq [string]$state.processStartedTicks
    } else {
      # Old state files recorded when the launcher wrote the record after spawn.
      $recordedAt = ([datetimeoffset]$state.startedAt).UtcDateTime
      $lagSeconds = ($recordedAt - $actualStart).TotalSeconds
      $sameStart = $lagSeconds -ge 0 -and $lagSeconds -le 15
    }
  } catch {
    Write-Host "[start] cannot verify pid $($state.pid): $($_.Exception.Message)"
    exit 4
  }
  if ($procPath -ne $recordedExe -or -not $sameStart) {
    Write-Host "[start] refusing to stop pid $($state.pid): executable or process start time mismatch"
    exit 4
  }
  Write-Host "[start] stopping pid $($state.pid) ..."
  if (-not $proc.HasExited) { Stop-Process -InputObject $proc -Force }
  if (-not $proc.WaitForExit(15000)) {
    Write-Host "[start] pid $($state.pid) is still running after 15 seconds."
    exit 1
  }
  # The stopped launcher used the default database for this data directory.
  # A forced stop leaves its marker for normal recovery. Clear it here for
  # rollbacks to older binaries. A live Simo opens its lease without delete sharing.
  $dbLease = Join-Path $DataDir 'simo.db.lock'
  if (Test-Path -LiteralPath $dbLease -PathType Leaf) {
    $owner = Get-Content -LiteralPath $dbLease -Raw
    if ($owner -match "^pid=$pidFromState started=\d+\s*$") {
      Remove-Item -LiteralPath $dbLease
    }
  }
  $proc.Dispose()
  Write-Host "[start] stopped."
  exit 0
}

# ---------------------------------------------------------------- resolve + validate
try {
  $exePath = Resolve-SimoExe -Path $Exe
  $hp = Get-ListenHostPort -Addr $Listen
} catch {
  Write-Host ("[start] " + $_.Exception.Message)
  exit 4
}
$listenHost = $hp.Host
$port = $hp.Port

New-Item -ItemType Directory -Force -Path $DataDir, $LogDir | Out-Null

# already-running guard: state file points at a live process
$existing = Read-StateFile
if ($existing) {
  $oldPid = 0
  [void][int]::TryParse([string]$existing.pid, [ref]$oldPid)
  if ($oldPid -gt 0 -and (Get-Process -Id $oldPid -ErrorAction SilentlyContinue)) {
    Write-Host "[start] Simo already running for this data dir: pid=$oldPid listen=$($existing.listen)"
    Write-Host "        stop it with: .\start.ps1 -Stop -DataDir `"$DataDir`""
    exit 2
  }
}

# single-instance lock (exclusive file handle; released automatically if this script exits)
try {
  $lockStream = [System.IO.File]::Open($lockPath, [System.IO.FileMode]::OpenOrCreate, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)
} catch {
  Write-Host "[start] another start.ps1 is already working on this data dir (lock file: $lockPath)"
  exit 2
}

# port-in-use detection
$ownerPid = Get-PortOwnerPid -Port $port
if ($ownerPid -ne 0) {
  if (Test-SimoHealth -HostName $listenHost -Port $port) {
    Write-Host "[start] port $port is already serving a Simo instance (pid=$ownerPid); not starting a second one."
  } else {
    Write-Host "[start] port $port is in use by another program (pid=$ownerPid); choose -Listen host:port"
  }
  if ($lockStream) { $lockStream.Dispose() }
  exit 3
}

# ---------------------------------------------------------------- start
$stamp = (Get-Date).ToString('yyyyMMdd-HHmmss-fff')
$outLog = Join-Path $LogDir ("simo-" + $stamp + ".out.log")
$errLog = Join-Path $LogDir ("simo-" + $stamp + ".err.log")

$env:SIMO_HOME = $DataDir
$argList = @('serve', '-addr', $Listen)
if ($Model -ne 'auto') {
  $argList += @('-model', $Model)
} elseif (-not $env:SIMO_MODEL -and -not $env:SIMO_LLM -and -not $env:SIMO_API_KEY -and
          -not $env:DEEPSEEK_API_KEY -and -not $env:SIMO_CONFIG -and
          -not (Test-Path -LiteralPath (Join-Path $DataDir 'model.local.json'))) {
  $configPath = Join-Path $DataDir 'config.local.json'
  if (-not (Test-Path -LiteralPath $configPath)) {
    # A first launch records mock mode as a preference, so Settings can change it.
    [System.IO.File]::WriteAllText($configPath, '{"modelMode":"mock"}', (New-Object System.Text.UTF8Encoding($false)))
  } else {
    try {
      $configured = Get-Content -LiteralPath $configPath -Raw | ConvertFrom-Json
      if (-not $configured.apiKey -and -not $configured.modelMode -and -not $configured.llm -and
          $configured.model -notin @('mock', 'real')) {
        # Keep legacy, unstamped portable installations usable without a key.
        $argList += @('-model', 'mock')
      }
    } catch {
      # The service reports invalid configuration through its startup log.
    }
  }
}

Write-Host "[start] Simo"
Write-Host "        exe:   $exePath"
Write-Host "        data:  $DataDir"
Write-Host "        model: $Model"
Write-Host "        url:   http://${listenHost}:$port"
Write-Host "        logs:  $LogDir"

try {
  $proc = Start-SimoProcess -Path $exePath -Arguments $argList -Directory $DataDir -OutputLog $outLog -ErrorLog $errLog
} catch {
  Write-Host "[start] could not launch Simo: $($_.Exception.Message)"
  Show-SimoLogTail
  $lockStream.Dispose()
  exit 1
}

$processStartedTicks = ''
try { $processStartedTicks = [string]$proc.StartTime.ToUniversalTime().Ticks } catch { }
$state = [ordered]@{
  pid = $proc.Id; exe = $exePath; listen = $Listen; dataDir = $DataDir; model = $Model
  startedAt = (Get-Date).ToString('o'); processStartedTicks = $processStartedTicks
  stdoutLog = $outLog; stderrLog = $errLog
} | ConvertTo-Json -Depth 3
try {
  Set-Content -LiteralPath $statePath -Value $state -Encoding UTF8
} catch {
  if (-not $proc.HasExited) { $proc.Kill(); [void]$proc.WaitForExit(5000) }
  $lockStream.Dispose()
  Write-Host "[start] could not record the launched process: $($_.Exception.Message)"
  exit 1
}

# health check
$ready = $false
$deadline = (Get-Date).AddSeconds([Math]::Max(5, $HealthTimeoutSec))
while ((Get-Date) -lt $deadline) {
  if ($proc.HasExited) { break }
  if (Test-SimoHealth -HostName $listenHost -Port $port) { $ready = $true; break }
  Start-Sleep -Milliseconds 300
}

if (-not $ready) {
  Write-Host "[start] health check failed (http://${listenHost}:$port/api/health)"
  if (-not $proc.HasExited) {
    Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
    Start-Sleep -Milliseconds 500
  }
  Show-SimoLogTail
  if ($proc.HasExited) { Write-Host "[start] process exited with code $($proc.ExitCode)" }
  if ($lockStream) { $lockStream.Dispose() }
  exit 1
}

Write-Host "[start] ready: http://${listenHost}:$port  (pid=$($proc.Id))"
if ($OpenBrowser) { Start-Process ("http://" + $listenHost + ":" + $port) | Out-Null }

if ($Background) {
  Write-Host "[start] running in background; stop with: .\start.ps1 -Stop -DataDir `"$DataDir`""
  $proc.Dispose()
  if ($lockStream) { $lockStream.Dispose() }
  exit 0
}

# foreground: wait for the server; Ctrl+C stops this script and the child
try {
  Write-Host "[start] Ctrl+C to stop."
  $proc.WaitForExit()
  exit $proc.ExitCode
} finally {
  if (-not $proc.HasExited) { Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue }
  if ($lockStream) { try { $lockStream.Dispose() } catch { } }
}
