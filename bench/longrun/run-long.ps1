# Long orderbook runs on Windows. From PowerShell, in this folder:
#
#   powershell -ExecutionPolicy Bypass -File .\run-long.ps1 -Test engine -Hours 8
#   powershell -ExecutionPolicy Bypass -File .\run-long.ps1 -Test soak   -Hours 24
#
# engine: the bare engine under steady load, half the time at GOGC=100, half at 800.
# soak:   the gateway, inside WSL2, on this machine only: three books, 1,000 messages/s.
# Run one at a time: they would slow each other down. Results go to .\results.
# The PC is kept awake while this runs; the screen may still turn off.
param(
  [ValidateSet('engine', 'soak')][string]$Test = 'engine',
  [ValidateRange(0.001, 200)][double]$Hours = 8
)
$ErrorActionPreference = 'Stop'
Set-Location $PSScriptRoot
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
$out = Join-Path $PSScriptRoot "results\$Test-$stamp"
New-Item -ItemType Directory -Force $out | Out-Null

Add-Type -Namespace Win -Name Power -MemberDefinition '[DllImport("kernel32.dll")] public static extern uint SetThreadExecutionState(uint f);'
[void][Win.Power]::SetThreadExecutionState([Convert]::ToUInt32('80000001', 16)) # stay awake

function Seconds([double]$h) { '{0}s' -f [int][Math]::Max(1, [Math]::Round($h * 3600)) }
try {
  $cpu = (Get-CimInstance Win32_Processor | Select-Object -First 1).Name
  "$env:OS  $([Environment]::OSVersion.Version)  $cpu  started $(Get-Date -Format s)  test $Test  hours $Hours" |
    Tee-Object "$out\machine.txt"

  if ($Test -eq 'engine') {
    $each = Seconds ($Hours / 2)
    $every = Seconds ([Math]::Min(1 / 6, $Hours / 8))
    foreach ($g in '100', '800') {
      $env:GOGC = $g
      Write-Host "`nGOGC=$g for $each"
      & .\bin\windows-amd64\obsustain.exe -duration $each -interval $every | Tee-Object "$out\engine-gogc$g.txt"
      if ($LASTEXITCODE -ne 0) { throw "obsustain exited $LASTEXITCODE" }
    }
    Remove-Item Env:GOGC
  }
  else {
    # The gateway's log does not work on Windows itself, so this runs it in WSL2.
    if (-not (Get-Command wsl.exe -ErrorAction SilentlyContinue)) { throw 'WSL is not installed. In an administrator PowerShell: wsl --install   then restart.' }
    & wsl.exe -e uname -s | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'WSL has no Linux installed yet. Run: wsl --install -d Ubuntu   and open it once.' }
    & wsl.exe -e bash ./run-long.sh soak $Hours.ToString([Globalization.CultureInfo]::InvariantCulture)
    if ($LASTEXITCODE -ne 0) { throw "the soak exited $LASTEXITCODE" }
  }
  if ($Test -eq 'engine') { Write-Host "`nDone. Results: $out" }
}
finally {
  [void][Win.Power]::SetThreadExecutionState([Convert]::ToUInt32('80000000', 16))
}
