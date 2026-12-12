# Run the original or adapted script in this PowerShell process so both service
# launches are its direct children, including a service left by a terminating error.
param(
    [Parameter(Mandatory)] [string]$Source,
    [Parameter(Mandatory)] [string]$Binary,
    [Parameter(Mandatory)] [int]$Port
)
$ErrorActionPreference = 'Stop'
$expectedExe = (Resolve-Path -LiteralPath $Binary).Path
$endpoint = [regex]::Escape("127.0.0.1:$Port") + '(?=\s|"$|$)'
$code = 1
try {
    & $Source -Exe $expectedExe -Port $Port
    $code = $LASTEXITCODE
} finally {
    $children = @(Get-CimInstance Win32_Process -Filter "ParentProcessId = $PID")
    foreach ($child in $children) {
        if ($child.ExecutablePath -ne $expectedExe -or $child.CommandLine -notmatch $endpoint) { continue }
        $owned = Get-Process -Id $child.ProcessId -ErrorAction SilentlyContinue
        if ($null -eq $owned) { continue }
        try {
            if ($owned.Path -eq $expectedExe -and -not $owned.HasExited) {
                $owned.Kill()
                if (-not $owned.WaitForExit(5000)) { throw "Own service did not exit: $($child.ProcessId)" }
                Write-Host "[SERVICE-CLEANUP] pid=$($child.ProcessId) parent=$PID port=$Port"
            }
        } finally {
            $owned.Dispose()
        }
    }
}
exit $code
