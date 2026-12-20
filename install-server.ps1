<#
.SYNOPSIS
    One-command SIP gateway server install for Windows (no WSL, no admin).

.EXAMPLE
    irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/install-server.ps1 -OutFile $env:TEMP\install-server.ps1; & $env:TEMP\install-server.ps1

.DESCRIPTION
    Downloads the SIP engine, frps and voice prompts into
    $env:LOCALAPPDATA\SipServer, generates the admin password and relay
    token, registers a Scheduled Task that starts the server hidden at
    logon, and starts it now. Panel: http://localhost:8080
    Safe to re-run: binaries update, config/password/token are kept.
#>
[CmdletBinding()]
param([string]$InstallDir = (Join-Path $env:LOCALAPPDATA "SipServer"))

$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$FrpVersion = "0.72.1"
$ReleaseBase = "https://github.com/rafixbo/sip-callback-gateway/releases/download/v2.1.5"
$HerokuMirror = "https://sip-callback-rafi-9f126e38e439.herokuapp.com/engine/bin"

$NativeArch = $env:PROCESSOR_ARCHITEW6432
if (-not $NativeArch) { $NativeArch = $env:PROCESSOR_ARCHITECTURE }
if ($NativeArch -eq "ARM64") { $Arch = "arm64" } else { $Arch = "amd64" }
Write-Host "== SIP gateway server install: windows/$Arch -> $InstallDir =="

New-Item -ItemType Directory -Force -Path $InstallDir, (Join-Path $InstallDir "config"), (Join-Path $InstallDir "sounds") | Out-Null
$TaskName = "SipServer"

# Stop previous copy before replacing binaries
try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue } catch { }
Get-Process -Name "sip-engine", "frps" -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith($InstallDir, [StringComparison]::OrdinalIgnoreCase) } |
    Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1

function Get-File($Url, $Out) {
    Write-Host "Downloading $Url ..."
    Invoke-WebRequest -Uri $Url -OutFile $Out -UseBasicParsing
}

# Engine + sounds from this project release
Get-File "$ReleaseBase/sip-engine-windows-$Arch.exe" (Join-Path $InstallDir "sip-engine.exe")
$SoundsZip = Join-Path $env:TEMP "sip-sounds.zip"
Get-File "$ReleaseBase/sounds.zip" $SoundsZip
Expand-Archive -Path $SoundsZip -DestinationPath (Join-Path $InstallDir "sounds") -Force

# frps relay server
$FrpZip = Join-Path $env:TEMP "frp-server.zip"
try { Get-File "$ReleaseBase/frp_${FrpVersion}_windows_$Arch.zip" $FrpZip }
catch { try { Get-File "$HerokuMirror/frp_${FrpVersion}_windows_$Arch.zip" $FrpZip } catch { Get-File "https://github.com/fatedier/frp/releases/download/v$FrpVersion/frp_${FrpVersion}_windows_$Arch.zip" $FrpZip } }
$FrpTmp = Join-Path $env:TEMP "frp-server-extract"
if (Test-Path $FrpTmp) { Remove-Item -Recurse -Force $FrpTmp }
Expand-Archive -Path $FrpZip -DestinationPath $FrpTmp -Force
$FrpsExe = Get-ChildItem -Path $FrpTmp -Recurse -Filter "frps.exe" | Select-Object -First 1
if (-not $FrpsExe) { throw "frps.exe not found in frp archive." }
Copy-Item $FrpsExe.FullName (Join-Path $InstallDir "frps.exe") -Force

# Secrets + server IP (generate once, keep on re-run)
function New-Secret {
    $Bytes = New-Object byte[] 16
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($Bytes)
    return ([BitConverter]::ToString($Bytes)).Replace("-", "").ToLower()
}
try { $ServerIp = (Invoke-WebRequest -Uri "http://api.ipify.org" -UseBasicParsing -TimeoutSec 5).Content.Trim() }
catch { $ServerIp = "127.0.0.1" }

$EnvFile = Join-Path $InstallDir "engine.env"
$AdminPassword = $null; $FrpToken = $null
if (Test-Path $EnvFile) {
    foreach ($Line in Get-Content $EnvFile) {
        if ($Line -match '^ADMIN_PASSWORD="?([^"]+)"?$') { $AdminPassword = $Matches[1] }
        if ($Line -match '^FRP_TOKEN="?([^"]+)"?$') { $FrpToken = $Matches[1] }
    }
    Write-Host "Existing config kept: $EnvFile"
}
if (-not $AdminPassword) { $AdminPassword = New-Secret }
if (-not $FrpToken) { $FrpToken = New-Secret }

@"
PANEL_LOCAL=1
ADMIN_PASSWORD="$AdminPassword"
LOCAL_PORT=5060
SHARED_RTP=1
TRUNK_PROXY=127.0.0.1:22651
TRUNK_MEDIA_PROXY=127.0.0.1:22651
PANEL_PORT=8080
GW_PUBLIC_IP="$ServerIp"
SERVER_IP="$ServerIp"
FRP_TOKEN="$FrpToken"
SIP_USER_AGENT="PortSIP UC Client Android - v13.0.1"
"@ | Set-Content -Path $EnvFile -Encoding ASCII

@"
bindPort = 7530
vhostHTTPPort = 7530
auth.method = "token"
auth.token = "$FrpToken"
allowPorts = [{ start = 22651, end = 22651 }]
"@ | Set-Content -Path (Join-Path $InstallDir "frps.toml") -Encoding ASCII

# Launcher: loads engine.env, starts frps + engine hidden
$Launcher = Join-Path $InstallDir "run-server.ps1"
@'
$Dir = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $Dir
foreach ($Line in Get-Content (Join-Path $Dir "engine.env")) {
    if ($Line -match '^([A-Z_]+)="?([^"]*)"?$') { Set-Item -Path "Env:$($Matches[1])" -Value $Matches[2] }
}
if (-not (Get-Process -Name "frps" -ErrorAction SilentlyContinue | Where-Object { $_.Path -like "$Dir*" })) {
    Start-Process -FilePath (Join-Path $Dir "frps.exe") -ArgumentList "-c", "frps.toml" -WorkingDirectory $Dir -WindowStyle Hidden -RedirectStandardOutput (Join-Path $Dir "frps.log") -RedirectStandardError (Join-Path $Dir "frps.err.log")
}
Start-Process -FilePath (Join-Path $Dir "sip-engine.exe") -WorkingDirectory $Dir -WindowStyle Hidden -RedirectStandardOutput (Join-Path $Dir "engine.log") -RedirectStandardError (Join-Path $Dir "engine.err.log")
'@ | Set-Content -Path $Launcher -Encoding ASCII

# Autostart at logon (Scheduled Task, per-user, no admin)
$Action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$Launcher`""
$Trigger = New-ScheduledTaskTrigger -AtLogOn
$Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
try {
    Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger -Settings $Settings -Force | Out-Null
    Write-Host "Autostart: Scheduled Task '$TaskName' at logon"
} catch {
    Write-Warning "Scheduled Task registration failed ($($_.Exception.Message)); using Startup folder fallback."
    try {
        $Startup = [Environment]::GetFolderPath("Startup")
        "@echo off`r`npowershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$Launcher`"`r`n" | Set-Content -Path (Join-Path $Startup "SipServer.cmd") -Encoding ASCII
        Write-Host "Autostart: Startup folder (SipServer.cmd)"
    } catch { Write-Warning "Startup fallback failed: $($_.Exception.Message)" }
}

try { & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $Launcher } catch { Write-Warning $_.Exception.Message }
$PanelOk = $false
foreach ($i in 1..15) {
    Start-Sleep -Seconds 1
    try { $r = Invoke-WebRequest -Uri "http://localhost:8080/" -UseBasicParsing -TimeoutSec 2; if ($r.StatusCode -eq 200) { $PanelOk = $true; break } } catch { }
}
if (-not $PanelOk) {
    Write-Warning "Panel did not respond on http://localhost:8080/ - install is NOT complete."
    Write-Host "If Windows Defender blocked frps.exe/sip-engine.exe: Windows Security -> Protection history -> Allow, then re-run this installer."
    Write-Host "Logs: $InstallDir\frps.err.log and $InstallDir\engine.err.log"
    exit 1
}

Write-Host ""
Write-Host "== Done =="
Write-Host "Panel:    http://localhost:8080/"
Write-Host "Username: admin"
Write-Host "Password: $AdminPassword"
Write-Host "SIP:      users enter $ServerIp (UDP, port 5060)"
Write-Host ""
Write-Host "Add a router/SBC (run on the router in the trunk country):"
Write-Host "  wget -O - https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.sh | sh -s -- $ServerIp $FrpToken"
Write-Host "Add a Windows PC relay:"
Write-Host "  irm https://raw.githubusercontent.com/rafixbo/sip-callback-gateway/main/frpc-install.ps1 -OutFile `$env:TEMP\frpc-install.ps1; & `$env:TEMP\frpc-install.ps1 -Server $ServerIp -Token $FrpToken"
Write-Host "The same ready commands are in Panel -> Settings -> Add router / SBC / PC."
Write-Host "Update later: re-run this script (config and secrets are kept)."
Write-Host "Stop: Stop-ScheduledTask -TaskName $TaskName; Get-Process sip-engine,frps -ErrorAction SilentlyContinue | Stop-Process"
