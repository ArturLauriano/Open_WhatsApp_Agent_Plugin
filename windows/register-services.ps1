[CmdletBinding()]
param([string]$Root=(Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'),
      [ValidateSet('bridge','worker','query','ondemand','mcp')][string[]]$Services=@('ondemand'),
      [Parameter(Mandatory)][PSCredential]$Owner)
$ErrorActionPreference = 'Stop'
$runner = Join-Path $Root 'app/service.ps1'
if (-not (Test-Path -LiteralPath $runner)) { throw "Missing $runner" }
$settings = New-ScheduledTaskSettingsSet -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) `
    -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew -StartWhenAvailable `
    -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
foreach ($service in $Services) {
    $name = "WhatsApp Dot Monitor - $service"
    $arguments = '-NoProfile -NonInteractive -File "{0}" -Root "{1}" -Service {2}' -f $runner,$Root,$service
    $act = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument $arguments
    Register-ScheduledTask -TaskName $name -Action $act -Trigger (New-ScheduledTaskTrigger -AtStartup) `
        -User $Owner.UserName -Password $Owner.GetNetworkCredential().Password -RunLevel Limited `
        -Settings $settings -Force | Out-Null
    Start-ScheduledTask -TaskName $name
}
