#Requires -RunAsAdministrator
[CmdletBinding()]
param()
$ErrorActionPreference = 'Stop'
$name = 'DotWhatsApp'
$ownerRoot = Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'
$token = Join-Path $ownerRoot 'read.token'
if (-not (Test-Path -LiteralPath $token)) { throw 'Abra o PowerShell como administrador na conta proprietária do monitor.' }
$repo = Split-Path $PSScriptRoot -Parent
$account = Get-LocalUser -Name $name -ErrorAction SilentlyContinue
if (-not $account) {
    $password = Read-Host "Crie a senha do usuário Windows $name" -AsSecureString
    $account = New-LocalUser -Name $name -Password $password -Description 'Cliente local do WhatsApp Dot Monitor'
}
$admins = Get-LocalGroup -SID 'S-1-5-32-544'
if (Get-LocalGroupMember -Group $admins | Where-Object { $_.SID -eq $account.SID }) {
    throw 'A conta do Dot precisa ser um usuário padrão.'
}
$users = Get-LocalGroup -SID 'S-1-5-32-545'
if (-not (Get-LocalGroupMember -Group $users | Where-Object { $_.SID -eq $account.SID })) {
    Add-LocalGroupMember -Group $users -Member $account
}
$stage = Join-Path $env:ProgramData 'WhatsAppDotMonitorClientSetup'
New-Item -ItemType Directory -Force -Path $stage | Out-Null
$dotAce = '*' + $account.SID.Value + ':(OI)(CI)RX'
icacls.exe $stage /inheritance:r /grant:r '*S-1-5-32-544:(OI)(CI)F' '*S-1-5-18:(OI)(CI)F' $dotAce | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'Não foi possível restringir o acesso à pasta de instalação do cliente.' }
New-Item -ItemType Directory -Force -Path (Join-Path $stage 'windows'),(Join-Path $stage 'skills/whatsapp-dot-monitor') | Out-Null
Copy-Item -LiteralPath $token,(Join-Path $repo 'dot_monitor.py') -Destination $stage -Force
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'install-client.ps1') -Destination (Join-Path $stage 'windows') -Force
Copy-Item -LiteralPath (Join-Path $repo 'skills/whatsapp-dot-monitor/SKILL.md') -Destination (Join-Path $stage 'skills/whatsapp-dot-monitor') -Force
Write-Output "Conta Windows: $name"
Write-Output "Instalador privado do cliente: $stage"
