<#
.SYNOPSIS
  Installs the Orbit agent for the current Windows user (least privilege).

.DESCRIPTION
  - Copies compute-hub-agent.exe / compute-hub-agentw.exe to %LOCALAPPDATA%\ComputeHub\bin
  - Enrolls with a single-use token; the agent token is stored in
    %APPDATA%\ComputeHub\agent.json with an owner-only ACL.
  - Registers a per-user Scheduled Task ("Compute Hub Agent") that starts at sign-in,
    runs with limited (non-elevated) rights in the interactive session, and restarts
    on failure. No Windows service, no SYSTEM account, no admin rights required.
  - Never changes BitLocker, UAC, Defender, firewall or power settings. Wake-on-LAN
    readiness is only *reported* (read-only); enabling it is left to you.

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\install-agent-windows.ps1 `
    -Server https://vivo.your-tailnet.ts.net -Token che_xxx -Name "Windows Desktop (7600X)"

.EXAMPLE
  powershell -ExecutionPolicy Bypass -File .\install-agent-windows.ps1 -Uninstall
#>
[CmdletBinding(DefaultParameterSetName = 'Install')]
param(
  [Parameter(ParameterSetName = 'Install', Mandatory = $true)][string]$Server,
  [Parameter(ParameterSetName = 'Install', Mandatory = $true)][string]$Token,
  [Parameter(ParameterSetName = 'Install')][string]$Name = $env:COMPUTERNAME,
  [Parameter(ParameterSetName = 'Install')][switch]$AllowPowerActions,
  [Parameter(ParameterSetName = 'Install')][switch]$AllowServiceControl,
  [Parameter(ParameterSetName = 'Install')][switch]$AllowTerminal,
  [Parameter(ParameterSetName = 'Install')][switch]$AllowTunnels,
  [Parameter(ParameterSetName = 'Install')][switch]$AllowSshKeys,
  [Parameter(ParameterSetName = 'Install')][string]$UpdateKey,
  [Parameter(ParameterSetName = 'Install')][string]$BinaryDir = '',
  [Parameter(ParameterSetName = 'Install')][switch]$FullAccess,
  [Parameter(ParameterSetName = 'Uninstall', Mandatory = $true)][switch]$Uninstall
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # downloads are far slower with the bar
$ServerUpdateKey = '' # filled in when the control plane serves this script
$SharedFolder = Join-Path $env:USERPROFILE 'Orbit'

$TaskName   = 'Compute Hub Agent'
$InstallDir = Join-Path $env:LOCALAPPDATA 'ComputeHub\bin'
$LogPath    = Join-Path $env:LOCALAPPDATA 'ComputeHub\agent.log'
$ConfigPath = Join-Path $env:APPDATA 'ComputeHub\agent.json'
$UserId     = [System.Security.Principal.WindowsIdentity]::GetCurrent().Name

function Remove-AgentTask {
  $existing = Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
  if ($existing) {
    Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
  }
  Get-Process -Name 'compute-hub-agentw' -ErrorAction SilentlyContinue | Stop-Process -Force -ErrorAction SilentlyContinue
}

if ($Uninstall) {
  Remove-AgentTask
  Remove-Item -Recurse -Force $InstallDir -ErrorAction SilentlyContinue
  Write-Host "Removed scheduled task and binaries."
  Write-Host "Config (contains the device token) kept at $ConfigPath - delete it and revoke the device in the dashboard to fully decommission."
  return
}

if ($Server -notmatch '^https?://') { throw "-Server must start with https:// (or http:// for local testing)" }
if ($Server -like 'http://*' -and $Server -notmatch '^http://(127\.0\.0\.1|localhost)(:|/|$)') {
  Write-Warning "Using plain HTTP to a non-loopback server. Prefer your Tailscale HTTPS URL."
}

# Locate binaries: explicit dir, next to this script (release zip), repo bin/, or build from source.
$candidates = @()
if ($BinaryDir) { $candidates += $BinaryDir }
$candidates += $PSScriptRoot
$candidates += (Join-Path $PSScriptRoot '..\bin\windows-amd64')
$src = $candidates | Where-Object { Test-Path (Join-Path $_ 'compute-hub-agentw.exe') } | Select-Object -First 1

# Nothing local to install from: fetch from the control plane before touching
# the running agent.
$download = $null
if (-not $src -and -not (Test-Path (Join-Path $PSScriptRoot '..\services\agent'))) {
  $download = Join-Path ([IO.Path]::GetTempPath()) ('orbit-' + [guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Force -Path $download | Out-Null
  Write-Host "Downloading the agent from $Server ..."
  foreach ($file in 'compute-hub-agent.exe', 'compute-hub-agentw.exe') {
    Invoke-WebRequest -UseBasicParsing -Headers @{ Authorization = "Bearer $Token" } `
      -Uri "$($Server.TrimEnd('/'))/api/v1/agent/install/files/windows-amd64/$file" -OutFile (Join-Path $download $file)
  }
  $src = $download
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Remove-AgentTask

if ($src) {
  Copy-Item (Join-Path $src 'compute-hub-agent.exe')  $InstallDir -Force
  Copy-Item (Join-Path $src 'compute-hub-agentw.exe') $InstallDir -Force
} elseif (Get-Command go -ErrorAction SilentlyContinue) {
  $agentSrc = Join-Path $PSScriptRoot '..\services\agent'
  if (-not (Test-Path $agentSrc)) { throw "No prebuilt binaries found and agent source not available at $agentSrc" }
  Write-Host "Building agent from source..."
  Push-Location $agentSrc
  try {
    go build -trimpath -o (Join-Path $InstallDir 'compute-hub-agent.exe') ./cmd/agent
    if ($LASTEXITCODE -ne 0) { throw "go build (console) failed" }
    go build -trimpath -ldflags '-H=windowsgui' -o (Join-Path $InstallDir 'compute-hub-agentw.exe') ./cmd/agent
    if ($LASTEXITCODE -ne 0) { throw "go build (windowless) failed" }
  } finally { Pop-Location }
} else {
  throw "compute-hub-agentw.exe not found. Run 'make dist-agent' on the control plane and copy the windows zip here, or install Go."
}

$cli  = Join-Path $InstallDir 'compute-hub-agent.exe'
$bgw  = Join-Path $InstallDir 'compute-hub-agentw.exe'

Write-Host "Enrolling with $Server ..."
$enrollArgs = @('enroll', '--server', $Server, '--token', $Token, '--name', $Name, '--config', $ConfigPath)
if ($AllowPowerActions -or $FullAccess) { $enrollArgs += '--allow-power-actions' }
if ($AllowServiceControl -or $FullAccess) { $enrollArgs += '--allow-service-control' }
if ($AllowTerminal -or $FullAccess) { $enrollArgs += '--allow-terminal' }
if ($AllowTunnels -or $FullAccess) { $enrollArgs += '--allow-tunnels' }
if ($AllowSshKeys) { $enrollArgs += '--allow-ssh-keys' }
if ($FullAccess) {
  if (-not $UpdateKey) { $UpdateKey = $ServerUpdateKey }
  New-Item -ItemType Directory -Force -Path $SharedFolder | Out-Null
  $enrollArgs += @('--file-roots', $SharedFolder, '--allow-file-write')
}
if ($UpdateKey) { $enrollArgs += @('--update-key', $UpdateKey) }
& $cli @enrollArgs
if ($LASTEXITCODE -ne 0) { throw "Enrollment failed (exit $LASTEXITCODE). Tokens are single-use: generate a new one if it was consumed." }

$action    = New-ScheduledTaskAction -Execute $bgw -Argument ("run --config `"{0}`" --log-file `"{1}`"" -f $ConfigPath, $LogPath)
$trigger   = @(
  New-ScheduledTaskTrigger -AtLogOn -User $UserId
  # Every five minutes: a no-op while running (IgnoreNew), a restart if it is not.
  New-ScheduledTaskTrigger -Once -At (Get-Date) -RepetitionInterval (New-TimeSpan -Minutes 5)
)
$principal = New-ScheduledTaskPrincipal -UserId $UserId -LogonType Interactive -RunLevel Limited
$settings  = New-ScheduledTaskSettingsSet `
  -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable `
  -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
  -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
  -Description 'Orbit node agent (per-user, least privilege). Managed by install-agent-windows.ps1.' | Out-Null
Start-ScheduledTask -TaskName $TaskName

Write-Host ""
if ($download) { Remove-Item -Recurse -Force $download -ErrorAction SilentlyContinue }
Write-Host "Installed scheduled task '$TaskName' (runs at your sign-in, non-elevated)."
Write-Host "Logs:   $LogPath"
Write-Host "Status: & '$cli' status --config '$ConfigPath'"

# ---- Read-only Wake-on-LAN readiness report ----
Write-Host ""
Write-Host "Wake-on-LAN readiness (read-only check, nothing is changed):"
try {
  $adapters = Get-NetAdapter -Physical -ErrorAction Stop | Where-Object { $_.Status -eq 'Up' }
  foreach ($a in $adapters) {
    $pm = Get-NetAdapterPowerManagement -Name $a.Name -ErrorAction SilentlyContinue
    $magic = if ($pm) { $pm.WakeOnMagicPacket } else { 'unknown (needs admin to read)' }
    Write-Host ("  {0,-20} {1}  {2,-18} WakeOnMagicPacket: {3}" -f $a.Name, $a.MacAddress, $a.MediaType, $magic)
  }
} catch {
  Write-Host "  Could not query adapters: $($_.Exception.Message)"
}
Write-Host "  For WoL from shutdown you also need BIOS/UEFI 'Wake on LAN' (and ErP / deep sleep disabled)."
Write-Host "  Orbit marks WoL as verified only after a real wake brings this agent back online."
