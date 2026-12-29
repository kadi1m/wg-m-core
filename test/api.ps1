# Tries every API endpoint of a running hub, over the VPN, with one API key.
# It makes a device called api-test-XXXX and deletes it again.
#   .\test\api.ps1                      asks for the key
#   .\test\api.ps1 -Url http://10.99.0.1:8090
param([string]$Url = 'http://10.99.0.1:8090')

Add-Type -AssemblyName System.Net.Http
$key = $env:WGMCORE_KEY
if (-not $key) {
    $s = Read-Host 'API key (hidden)' -AsSecureString
    $key = (New-Object System.Net.NetworkCredential('', $s)).Password
}
$key = $key.Trim()
$http = New-Object System.Net.Http.HttpClient
$http.Timeout = [TimeSpan]::FromSeconds(10)
$script:pass = 0
$script:fail = 0

function Invoke-Api([string]$Method, [string]$Path, [string]$Body = '', [string]$Token = $key) {
    $req = New-Object System.Net.Http.HttpRequestMessage((New-Object System.Net.Http.HttpMethod $Method), "$Url$Path")
    if ($Token) { [void]$req.Headers.TryAddWithoutValidation('Authorization', "Bearer $Token") }
    if ($Body) { $req.Content = New-Object System.Net.Http.StringContent($Body, [Text.Encoding]::UTF8, 'application/json') }
    try { $res = $http.SendAsync($req).GetAwaiter().GetResult() }
    catch { return [pscustomobject]@{ Code = 0; Json = $null; Error = $_.Exception.GetBaseException().Message } }
    $text = $res.Content.ReadAsStringAsync().GetAwaiter().GetResult()
    $json = $null
    if ($text) { try { $json = $text | ConvertFrom-Json } catch { } }
    [pscustomobject]@{ Code = [int]$res.StatusCode; Json = $json; Error = $json.error.message }
}

function Test-Call([string]$What, [int]$Want, $Got, [bool]$Also = $true) {
    if ($Got.Code -eq $Want -and $Also) {
        $script:pass++
        Write-Host ('ok    {0,-46} {1}' -f $What, $Got.Code)
    } else {
        $script:fail++
        Write-Host ('FAIL  {0,-46} got {1}, wanted {2}  {3}' -f $What, $Got.Code, $Want, $Got.Error) -ForegroundColor Red
    }
}

$r = Invoke-Api GET /healthz -Token ''
if ($r.Code -eq 0) { Write-Host "Cannot reach $Url - is the VPN active? ($($r.Error))" -ForegroundColor Red; exit 1 }
Test-Call 'GET /healthz, no key' 200 $r
Test-Call 'GET /readyz, no key' 200 (Invoke-Api GET /readyz -Token '')
Test-Call 'GET /v1/devices, no key' 401 (Invoke-Api GET /v1/devices -Token '')
Test-Call 'GET /v1/devices, wrong key' 401 (Invoke-Api GET /v1/devices -Token 'wgk_live_wrong')
$r = Invoke-Api GET /v1/devices
Test-Call 'GET /v1/devices, your key' 200 $r
if ($r.Code -ne 200) { Write-Host 'The key does not work, so the rest is skipped.' -ForegroundColor Red; exit 1 }

$name = 'api-test-{0:x4}' -f (Get-Random -Maximum 65536)
$id = $null
try {
    $new = Invoke-Api POST '/v1/devices?qr=1' "{`"name`":`"$name`"}"
    $id = $new.Json.device.id
    Test-Call 'POST /v1/devices' 201 $new ($new.Json.config -like '*PrivateKey = *' -and [bool]$new.Json.qr_png)
    if (-not $id) { Write-Host 'No device was made, so the rest is skipped.' -ForegroundColor Red; exit 1 }
    Write-Host "      made $name at $($new.Json.device.address)"
    Test-Call 'POST the same name again' 409 (Invoke-Api POST /v1/devices "{`"name`":`"$name`"}")
    Test-Call 'POST a bad name' 400 (Invoke-Api POST /v1/devices '{"name":"Not OK"}')
    Test-Call 'POST with an address (owner only)' 403 (Invoke-Api POST /v1/devices '{"name":"api-test-x","address":"10.99.0.9"}')
    $r = Invoke-Api GET "/v1/devices/$id"
    Test-Call 'GET /v1/devices/{id}' 200 $r ($r.Json.name -eq $name)
    $r = Invoke-Api POST "/v1/devices/$id/rotate"
    Test-Call 'POST /v1/devices/{id}/rotate' 200 $r ($r.Json.device.public_key -ne $new.Json.device.public_key -and $r.Json.device.address -eq $new.Json.device.address)
    Test-Call 'GET /v1/rules' 200 (Invoke-Api GET /v1/rules)
    Test-Call 'POST /v1/rules to the hub (owner only)' 403 (Invoke-Api POST /v1/rules "{`"action`":`"allow`",`"from`":`"$name`",`"to`":`"hub`"}")
    Test-Call 'GET /v1/keys (only on the hub itself)' 404 (Invoke-Api GET /v1/keys)
    $r = Invoke-Api GET /metrics
    $want = 403
    if ($r.Code -eq 200) { $want = 200 } # the key has metrics:read
    Test-Call 'GET /metrics (needs metrics:read)' $want $r
    $r = Invoke-Api DELETE "/v1/devices/$id"
    Test-Call 'DELETE /v1/devices/{id}' 204 $r
    if ($r.Code -eq 204) {
        $gone, $id = $id, $null
        Test-Call 'GET it after deleting' 404 (Invoke-Api GET "/v1/devices/$gone")
    }
} finally {
    if ($id) {
        $r = Invoke-Api DELETE "/v1/devices/$id"
        if ($r.Code -ne 204) { Write-Host "$name is still on the hub; remove it there with: device revoke" -ForegroundColor Red }
    }
}
Write-Host "`n$script:pass passed, $script:fail failed"
if ($script:fail) { exit 1 }
