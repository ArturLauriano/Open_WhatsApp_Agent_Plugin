[CmdletBinding()]
param([ValidateSet('bridge','worker','query','ondemand','panel','pair','recovery','directory','retry','mcp','send-approved','send-status','verify-recipient','verify-group','recover-history')][string]$Service,
      [string]$Root = (Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'))
$ErrorActionPreference = 'Stop'
$env:ALLOWLIST = Join-Path $Root 'policy/allowlist.json'
$env:MESSAGES_DB = Join-Path $Root 'source/messages.db'
$env:WDM_OUTBOUND_JOURNAL = Join-Path $Root 'outbound'
$env:SESSION_DB = Join-Path $Root 'session/whatsapp.db'
$recoveredSession = Join-Path $Root 'session/recovery.db'
$recoveryMarker = Join-Path $Root 'session/use-recovery'
if (Test-Path -LiteralPath $recoveryMarker) { $env:SESSION_DB = $recoveredSession }
$env:INDEX_DB = Join-Path $Root 'index/transcriptions.db'
$env:BRIDGE_TOKEN_FILE = Join-Path $Root 'bridge.token'
$env:QUERY_TOKEN_FILE = Join-Path $Root 'read.token'
$env:HF_HOME = Join-Path $Root 'models'
$env:OAUTH_PUBLIC_KEY = Join-Path $Root 'oauth-public.pem'
$env:BRIDGE_BIND = '127.0.0.1:8091'
$env:QUERY_BIND = '127.0.0.1'
$env:MCP_BIND = '127.0.0.1'
Set-Location -LiteralPath (Join-Path $Root 'app')
$py = Join-Path $Root 'venv/Scripts/python.exe'
if ($Service -eq 'recovery') {
    $env:SESSION_DB = $recoveredSession
    & .\bridge.exe pair
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    New-Item -ItemType File -Path $recoveryMarker -Force | Out-Null
    Write-Output 'Recovery session ready. Restart the on-demand service.'
    exit 0
}
if ($Service -eq 'panel') {
    $capability = (Get-Content -Raw -LiteralPath (Join-Path $Root 'panel.token')).Trim()
    Start-Process "http://127.0.0.1:8790/#$capability"
    exit
}
if ($Service -in 'pair','directory') {
    & .\bridge.exe $Service
    exit $LASTEXITCODE
}
# Owner-only operator commands; pass the approved JSON to the bridge over stdin.
# Keep payloads and interactive verification output out of service log files.
if ($Service -in 'send-approved','send-status','verify-recipient','verify-group','recover-history') {
    if ($Service -ne 'verify-recipient' -and -not [Console]::IsInputRedirected) {
        throw 'Provide the operator request over redirected standard input.'
    }
    $env:WDM_ON_DEMAND_ROOT = $Root
    & .\bridge.exe $Service
    exit $LASTEXITCODE
}
# Each process owns its log. Bound storage across restarts.
$logPath = Join-Path $Root "logs/$Service.log"
if ((Test-Path -LiteralPath $logPath) -and (Get-Item -LiteralPath $logPath).Length -gt 5MB) {
    Move-Item -LiteralPath $logPath -Destination "$logPath.old" -Force
}
# Native stderr includes ordinary status messages in Windows PowerShell.
$ErrorActionPreference = 'Continue'
switch ($Service) {
    'bridge' { & .\bridge.exe serve >> $logPath 2>&1 }
    'worker' { & $py -m monitor.worker >> $logPath 2>&1 }
    'retry'  { & $py -m monitor.worker --retry-failed }
    'query'  { & $py -m monitor.api >> $logPath 2>&1 }
    'ondemand' {
        $env:WDM_ON_DEMAND_ROOT = $Root
        & $py -m monitor.api >> $logPath 2>&1
    }
    'mcp'    { & $py -m monitor.remote >> $logPath 2>&1 }
}
exit $LASTEXITCODE
