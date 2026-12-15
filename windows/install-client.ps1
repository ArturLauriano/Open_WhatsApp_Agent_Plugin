[CmdletBinding()]
param([Parameter(Mandatory)][string]$ReadTokenFile)
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$client = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorClient'
$skill = Join-Path $env:USERPROFILE '.agents/skills/whatsapp-dot-monitor'
$inputToken = (Resolve-Path -LiteralPath $ReadTokenFile).ProviderPath
if ([IO.File]::ReadAllText($inputToken).Trim().Length -lt 32) { throw 'Invalid read credential' }
New-Item -ItemType Directory -Force -Path $client,$skill | Out-Null
Copy-Item -LiteralPath (Join-Path $repo 'dot_monitor.py') -Destination $client
Copy-Item -LiteralPath (Join-Path $repo 'skills/whatsapp-dot-monitor/SKILL.md') -Destination $skill
$destToken = Join-Path $client 'read.token'
if ($inputToken -ne $destToken) { Copy-Item -LiteralPath $inputToken -Destination $destToken }
Write-Output "Local CLI: $client"
Write-Output "Local skill: $skill"
