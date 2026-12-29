# Puts this Windows PC on the wg-m-core VPN. Sent by the hub.
# The code comes in through the environment: arguments show up in the task list.
param([string]$Code = $env:WGMCORE_CODE, [switch]$DryRun)
$ErrorActionPreference = 'Stop'
$env:WGMCORE_CODE = $null
$url = '@URL@'
$pin = '@PIN@'
$name = 'wg-m-core'
$service = "WireGuardTunnel`$$name"
$dir = Join-Path $env:ProgramData $name
if ($DryRun) { $dir = Join-Path $env:TEMP "$name-dry-run" }
$conf = Join-Path $dir "$name.conf"
$pending = Join-Path $dir 'pending'
$ascii = [Text.Encoding]::ASCII

function Stop-Join([string]$Text) { Write-Host "wg-m-core: $Text" -ForegroundColor Red; exit 1 }

# Any user may make folders in ProgramData. Whoever made one keeps control over
# it, so a folder is only good when it and all in it belong to somebody trusted,
# and nobody else may open them.
function Test-PrivateFolder([string]$Path, [string[]]$Trusted) {
    $folder = Get-Item -LiteralPath $Path -Force
    if (-not $folder.PSIsContainer -or -not (Get-Acl -LiteralPath $Path).AreAccessRulesProtected) { return $false }
    $sid = [Security.Principal.SecurityIdentifier]
    foreach ($item in @($folder) + @(Get-ChildItem -LiteralPath $Path -Force)) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { return $false }
        $acl = $item.GetAccessControl()
        if ($acl.GetOwner($sid).Value -notin $Trusted) { return $false }
        foreach ($rule in $acl.GetAccessRules($true, $true, $sid)) {
            if ($rule.IdentityReference.Value -notin $Trusted) { return $false }
        }
    }
    return $true
}

# The folder gets its permissions as it is made, so there is no moment in which
# somebody else can open it. A folder that is not good is moved out of the way.
function New-PrivateFolder([string]$Path, [string[]]$Trusted, [string]$Owner) {
    if (Test-Path -LiteralPath $Path) {
        if (Test-PrivateFolder $Path $Trusted) { return }
        Rename-Item -LiteralPath $Path -NewName ("{0}.old-{1}" -f (Split-Path $Path -Leaf), [Guid]::NewGuid().ToString('N').Substring(0, 8))
    }
    $sddl = "O:${Owner}G:${Owner}D:P" + (-join ($Trusted | ForEach-Object { "(A;OICI;FA;;;$_)" }))
    $acl = New-Object Security.AccessControl.DirectorySecurity
    $acl.SetSecurityDescriptorSddlForm($sddl)
    [IO.Directory]::CreateDirectory($Path, $acl) | Out-Null
    if (-not (Test-PrivateFolder $Path $Trusted)) { throw 'somebody else can open it' }
}

if (-not $Code) { Stop-Join 'the code is missing: paste the whole line' }
$me = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $DryRun -and -not $me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Stop-Join 'open PowerShell as administrator and paste the line again'
}

$wgDir = Join-Path $env:ProgramFiles 'WireGuard'
if (-not (Test-Path "$wgDir\wireguard.exe")) {
    Write-Host '==> installing WireGuard'
    if (-not (Get-Command winget -ErrorAction SilentlyContinue)) { Stop-Join 'install WireGuard from https://www.wireguard.com/install/ and paste the line again' }
    winget install --id WireGuard.WireGuard -e --silent --accept-package-agreements --accept-source-agreements | Out-Host
    if (-not (Test-Path "$wgDir\wireguard.exe")) { Stop-Join 'WireGuard did not install; get it from https://www.wireguard.com/install/ and paste the line again' }
}

# This folder holds the private key, so only administrators and the system may
# open it.
if ($DryRun) {
    New-Item -ItemType Directory -Force $dir | Out-Null
} else {
    $admins = 'S-1-5-32-544'
    try { New-PrivateFolder $dir @('S-1-5-18', $admins) $admins }
    catch { Stop-Join "could not protect $dir ($($_.Exception.Message)); delete that folder and paste the line again" }
}

# The same code gets the same key, so pasting the line again after a dropped
# connection picks up where it left.
$sha = [Security.Cryptography.SHA256]::Create()
$hash = [BitConverter]::ToString($sha.ComputeHash($ascii.GetBytes($Code)))
$private = $null
if (Test-Path $pending) {
    $old = @([IO.File]::ReadAllLines($pending))
    if ($old.Count -eq 2 -and $old[0] -eq $hash) { $private = $old[1] }
}
if (-not $private) {
    $private = (& "$wgDir\wg.exe" genkey).Trim()
    [IO.File]::WriteAllLines($pending, [string[]]@($hash, $private), $ascii)
}
$public = ($private | & "$wgDir\wg.exe" pubkey).Trim()

Write-Host '==> joining'
$body = Join-Path $dir 'request.json'
$answer = Join-Path $dir 'answer.json'
[IO.File]::WriteAllText($body, (@{ code = $Code; public_key = $public; host = $env:COMPUTERNAME } | ConvertTo-Json -Compress), $ascii)
$status = curl.exe -sSk --retry 3 --pinnedpubkey $pin -H 'Content-Type: application/json' --data-binary "@$body" -o $answer -w '%{http_code}' "$url/join"
$failed = $LASTEXITCODE -ne 0
Remove-Item $body -Force
if ($failed) { Stop-Join 'could not reach the hub' }
$j = [IO.File]::ReadAllText($answer) | ConvertFrom-Json
Remove-Item $answer -Force
if ($status -ne '200') {
    if ($status -match '^4' -and $status -ne '429') { Remove-Item $pending -Force }
    Stop-Join $j.error.message
}
# These go into a file that a system service reads, so take nothing odd.
if ($j.address -notmatch '^[0-9.]+$' -or $j.network -notmatch '^[0-9.]+/[0-9]+$' -or $j.hub_public_key -notmatch '^[A-Za-z0-9+/]{43}=$' -or $j.endpoint -notmatch '^[A-Za-z0-9.:\[\]-]+$') {
    Stop-Join "the hub's answer is not valid"
}

$taken = Get-NetRoute -DestinationPrefix $j.network -ErrorAction SilentlyContinue | Where-Object { $_.InterfaceAlias -ne $name } | Select-Object -First 1
if ($taken -and -not $DryRun) {
    Stop-Join "'$($taken.InterfaceAlias)' already uses $($j.network) on this PC. Remove that tunnel in the WireGuard app, then paste the line again"
}

[IO.File]::WriteAllText($conf, @"
[Interface]
PrivateKey = $private
Address = $($j.address)/32

[Peer]
PublicKey = $($j.hub_public_key)
Endpoint = $($j.endpoint)
AllowedIPs = $($j.network)
PersistentKeepalive = 25
"@, $ascii)
if ($DryRun) { Write-Host "dry run: $($j.name) would be at $($j.address); config in $conf"; exit 0 }

Write-Host '==> starting, now and at every boot'
if (Get-Service $service -ErrorAction SilentlyContinue) {
    & "$wgDir\wireguard.exe" /uninstalltunnelservice $name | Out-Null
    for ($n = 0; $n -lt 20 -and (Get-Service $service -ErrorAction SilentlyContinue); $n++) { Start-Sleep -Milliseconds 500 }
}
& "$wgDir\wireguard.exe" /installtunnelservice $conf | Out-Null
for ($n = 0; $n -lt 20 -and -not (Get-Service $service -ErrorAction SilentlyContinue); $n++) { Start-Sleep -Milliseconds 500 }
if (-not (Get-Service $service -ErrorAction SilentlyContinue)) { Stop-Join 'the tunnel service did not install' }
Set-Service $service -StartupType Automatic
Remove-Item $pending -Force

for ($n = 0; $n -lt 30; $n++) {
    Start-Sleep 1
    $seen = & "$wgDir\wg.exe" show $name latest-handshakes 2>$null
    if ($seen -and ($seen -split '\s+')[-1] -ne '0') {
        Write-Host "`nconnected: this PC is $($j.name), at $($j.address)" -ForegroundColor Green
        exit 0
    }
}
Stop-Join "joined as $($j.name) at $($j.address), but the hub does not answer yet. It keeps trying by itself; if it stays like this, check that UDP is open to $($j.endpoint)"
