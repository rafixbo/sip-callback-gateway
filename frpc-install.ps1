<#
.SYNOPSIS
    Universal SIP relay installer for Windows (no administrator rights needed).

.EXAMPLE
    powershell -ExecutionPolicy Bypass -File .\frpc-install.ps1 -Server 203.0.113.5 -Token YOUR_TOKEN -ProviderHost provider.example.com

.DESCRIPTION
    Downloads frpc and the SIP forwarder into $env:LOCALAPPDATA\SipRelay,
    writes frpc.toml and provider.env, registers a Scheduled Task that
    starts both hidden at logon (falling back to a Startup shortcut),
    and starts them now. Safe to re-run: files are replaced and the
    relay is restarted.
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string]$Server,

    [Parameter(Mandatory = $true)]
    [string]$Token,

    [string]$ProviderHost = "provider.example.com",

    # Optional: provider SIP IP; skips DNS lookup of ProviderHost.
    [string]$ProviderIp = "",

    # Optional: provider account API base URL (default https://ProviderHost).
    [string]$ProviderApiBase = ""
)

$ErrorActionPreference = "Stop"
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

$FrpVersion = "0.72.1"
$ReleaseBase = "https://github.com/rafixbo/sip-callback-gateway/releases/download/v2.1.5"
$HerokuMirror = "https://sip-callback-rafi-9f126e38e439.herokuapp.com/engine/bin"
$FrpBase = $ReleaseBase
$FrpUpstream = "https://github.com/fatedier/frp/releases/download/v$FrpVersion"
$ForwarderBase = $ReleaseBase

if ($Server -notmatch '^[A-Za-z0-9._:-]+$') { throw "Server contains unsupported characters." }
if ($ProviderHost -notmatch '^[A-Za-z0-9._-]+$') { throw "ProviderHost contains unsupported characters." }
if ($ProviderIp -and $ProviderIp -notmatch '^[A-Za-z0-9.:-]+$') { throw "ProviderIp contains unsupported characters." }
if (-not $ProviderApiBase) { $ProviderApiBase = "https://$ProviderHost" }
if ($ProviderApiBase -notmatch '^[A-Za-z0-9._:/-]+$') { throw "ProviderApiBase contains unsupported characters." }

# --- Detect architecture ----------------------------------------------------
$NativeArch = $env:PROCESSOR_ARCHITEW6432
if (-not $NativeArch) { $NativeArch = $env:PROCESSOR_ARCHITECTURE }
if ($NativeArch -eq "ARM64") { $Arch = "arm64" } else { $Arch = "amd64" }
Write-Host "Detected: windows/$Arch"

$InstallDir = Join-Path $env:LOCALAPPDATA "SipRelay"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
Write-Host "Install directory: $InstallDir"

$TaskName = "SipRelay"

# --- Stop any previous copy before replacing binaries -------------------------
try { Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue } catch { }
Get-Process -Name "frpc", "sip-forwarder" -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith($InstallDir, [StringComparison]::OrdinalIgnoreCase) } |
    Stop-Process -Force -ErrorAction SilentlyContinue
Start-Sleep -Seconds 1

# --- Download -------------------------------------------------------------------
$TempDir = Join-Path ([IO.Path]::GetTempPath()) ("sip-relay-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TempDir | Out-Null
try {
    $FrpAsset = "frp_${FrpVersion}_windows_${Arch}.zip"
    Write-Host "Downloading $FrpAsset ..."
    $FrpZip = Join-Path $TempDir $FrpAsset
    try { Invoke-WebRequest -Uri "$FrpBase/$FrpAsset" -OutFile $FrpZip -UseBasicParsing }
    catch { try { Invoke-WebRequest -Uri "$HerokuMirror/$FrpAsset" -OutFile $FrpZip -UseBasicParsing } catch { Invoke-WebRequest -Uri "$FrpUpstream/$FrpAsset" -OutFile $FrpZip -UseBasicParsing } }
    Expand-Archive -Path $FrpZip -DestinationPath (Join-Path $TempDir "frp") -Force
    $FrpcSrc = Get-ChildItem -Path (Join-Path $TempDir "frp") -Recurse -Filter "frpc.exe" |
        Select-Object -First 1
    if (-not $FrpcSrc) { throw "frpc.exe not found in $FrpAsset" }
    Copy-Item $FrpcSrc.FullName (Join-Path $InstallDir "frpc.exe") -Force

    $ForwarderAsset = "sip-forwarder-windows-$Arch.exe"
    Write-Host "Downloading $ForwarderAsset ..."
    Invoke-WebRequest -Uri "$ForwarderBase/$ForwarderAsset" `
        -OutFile (Join-Path $InstallDir "sip-forwarder.exe") -UseBasicParsing
    if ((Get-Item (Join-Path $InstallDir "sip-forwarder.exe")).Length -eq 0) {
        throw "Downloaded forwarder is empty."
    }
}
finally {
    Remove-Item $TempDir -Recurse -Force -ErrorAction SilentlyContinue
}

# --- Configuration ----------------------------------------------------------------
$TomlToken = $Token.Replace("\", "\\").Replace('"', '\"')
$FrpcToml = @"
serverAddr = "$Server"
serverPort = 7530
auth.method = "token"
auth.token = "$TomlToken"

[[proxies]]
name = "sip-trunk"
type = "udp"
localIP = "127.0.0.1"
localPort = 15060
remotePort = 22651

[[proxies]]
name = "balance"
type = "http"
localIP = "127.0.0.1"
localPort = 18080
customDomains = ["balance.local"]
"@
Set-Content -Path (Join-Path $InstallDir "frpc.toml") -Value $FrpcToml -Encoding ASCII

$ProviderEnv = @"
PROVIDER_HOST=$ProviderHost
PROVIDER_IP=$ProviderIp
PROVIDER_API_BASE=$ProviderApiBase
SERVER_IP=$Server
"@
Set-Content -Path (Join-Path $InstallDir "provider.env") -Value $ProviderEnv -Encoding ASCII

# Wrapper: runs the forwarder and frpc hidden together; if either exits,
# both stop so the Scheduled Task restart policy brings the pair back.
$RunScript = @'
$ErrorActionPreference = "Stop"
$Dir = $PSScriptRoot
$Forwarder = Start-Process -FilePath (Join-Path $Dir "sip-forwarder.exe") `
    -WorkingDirectory $Dir -WindowStyle Hidden -PassThru `
    -RedirectStandardOutput (Join-Path $Dir "forwarder.log") `
    -RedirectStandardError (Join-Path $Dir "forwarder.err.log")
$Frpc = Start-Process -FilePath (Join-Path $Dir "frpc.exe") `
    -ArgumentList @("-c", (Join-Path $Dir "frpc.toml")) `
    -WorkingDirectory $Dir -WindowStyle Hidden -PassThru `
    -RedirectStandardOutput (Join-Path $Dir "frpc.log") `
    -RedirectStandardError (Join-Path $Dir "frpc.err.log")
try {
    while (-not $Forwarder.HasExited -and -not $Frpc.HasExited) {
        Start-Sleep -Seconds 2
        $Forwarder.Refresh()
        $Frpc.Refresh()
    }
}
finally {
    foreach ($Proc in @($Forwarder, $Frpc)) {
        if (-not $Proc.HasExited) {
            Stop-Process -Id $Proc.Id -Force -ErrorAction SilentlyContinue
        }
    }
}
exit 1
'@
$RunScriptPath = Join-Path $InstallDir "run.ps1"
Set-Content -Path $RunScriptPath -Value $RunScript -Encoding ASCII

$PowerShellExe = Join-Path $PSHOME "powershell.exe"
$RunArguments = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$RunScriptPath`""

# --- Autostart: Scheduled Task at logon, Startup shortcut as fallback -------------
$Autostart = $null
try {
    $Action = New-ScheduledTaskAction -Execute $PowerShellExe -Argument $RunArguments `
        -WorkingDirectory $InstallDir
    $Trigger = New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME
    $Principal = New-ScheduledTaskPrincipal -UserId $env:USERNAME `
        -LogonType Interactive -RunLevel Limited
    $Settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries `
        -DontStopIfGoingOnBatteries -RestartCount 999 `
        -RestartInterval (New-TimeSpan -Minutes 1) `
        -ExecutionTimeLimit (New-TimeSpan -Seconds 0) `
        -MultipleInstances IgnoreNew
    Register-ScheduledTask -TaskName $TaskName -Action $Action -Trigger $Trigger `
        -Principal $Principal -Settings $Settings -Force | Out-Null
    $Autostart = "Scheduled Task '$TaskName' at logon"
}
catch {
    Write-Warning "Could not register the Scheduled Task ($($_.Exception.Message)); using a Startup shortcut instead."
    $StartupDir = [Environment]::GetFolderPath("Startup")
    $ShortcutPath = Join-Path $StartupDir "SipRelay.lnk"
    $Shell = New-Object -ComObject WScript.Shell
    $Shortcut = $Shell.CreateShortcut($ShortcutPath)
    $Shortcut.TargetPath = $PowerShellExe
    $Shortcut.Arguments = $RunArguments
    $Shortcut.WorkingDirectory = $InstallDir
    $Shortcut.WindowStyle = 7
    $Shortcut.Description = "SIP relay (frpc + forwarder)"
    $Shortcut.Save()
    $Autostart = "Startup shortcut ($ShortcutPath)"
}

# --- Start now -----------------------------------------------------------------------
# Clear old logs so the self-check below cannot match a previous run.
Remove-Item (Join-Path $InstallDir "frpc.log"), (Join-Path $InstallDir "frpc.err.log") `
    -Force -ErrorAction SilentlyContinue
if ($Autostart -like "Scheduled Task*") {
    Start-ScheduledTask -TaskName $TaskName
}
else {
    Start-Process -FilePath $PowerShellExe -ArgumentList $RunArguments `
        -WorkingDirectory $InstallDir -WindowStyle Hidden
}
Start-Sleep -Seconds 3

# --- Self-check: frpc must actually log in and register both proxies ---------------------
# Running processes alone do not prove the relay connected (for example, an
# frp version mismatch leaves frpc running but never logged in).
$FrpcLogPaths = @((Join-Path $InstallDir "frpc.log"), (Join-Path $InstallDir "frpc.err.log"))
$RelayConnected = $false
for ($Attempt = 0; $Attempt -lt 8; $Attempt++) {
    $FrpcLog = ""
    foreach ($LogPath in $FrpcLogPaths) {
        if (Test-Path $LogPath) {
            $FrpcLog += (Get-Content $LogPath -Raw -ErrorAction SilentlyContinue)
        }
    }
    if ($FrpcLog -match "login to server success" -and $FrpcLog -match "proxy added") {
        $RelayConnected = $true
        break
    }
    Start-Sleep -Seconds 2
}

# --- Report -----------------------------------------------------------------------------
$Running = Get-Process -Name "frpc", "sip-forwarder" -ErrorAction SilentlyContinue |
    Where-Object { $_.Path -and $_.Path.StartsWith($InstallDir, [StringComparison]::OrdinalIgnoreCase) }

Write-Host ""
Write-Host "SIP relay installed."
Write-Host "  Directory : $InstallDir"
Write-Host "  Server    : ${Server}:7530 (udp trunk 15060 -> 22651, balance.local -> 127.0.0.1:18080)"
Write-Host "  Provider  : $ProviderHost"
Write-Host "  Autostart : $Autostart"
if ($Running) {
    foreach ($Proc in $Running) {
        Write-Host "  Running   : $($Proc.ProcessName) (PID $($Proc.Id))"
    }
}
else {
    Write-Warning "Processes are not running yet; check frpc.log and forwarder.log in $InstallDir"
}
if ($RelayConnected) {
    Write-Host "  Relay     : Connected (frpc login and proxy registration confirmed)"
}
else {
    Write-Warning "Relay NOT connected: frpc did not confirm login/proxy registration. Check that the server is reachable on port 7530 and the token is correct. Last frpc.log lines:"
    foreach ($LogPath in $FrpcLogPaths) {
        if (Test-Path $LogPath) {
            Get-Content $LogPath -Tail 20 -ErrorAction SilentlyContinue |
                ForEach-Object { Write-Host "    $_" }
        }
    }
}
Write-Host "  Logs      : $InstallDir\frpc.log , $InstallDir\forwarder.log"
Write-Host "  Stop      : Stop-ScheduledTask -TaskName $TaskName; Get-Process frpc,sip-forwarder -ErrorAction SilentlyContinue | Stop-Process"
