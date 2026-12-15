[CmdletBinding()]
param([string]$Root = (Join-Path $env:LOCALAPPDATA 'WhatsAppDotMonitorOwner'), [string]$Go = 'go')
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
function Check-Exit { if ($LASTEXITCODE -ne 0) { throw "Installation step failed ($LASTEXITCODE)" } }
py -3.11 (Join-Path $repo 'admin_setup.py') --directory $Root
Check-Exit
foreach ($name in @('app','session','source','index','models','logs')) {
    New-Item -ItemType Directory -Path (Join-Path $Root $name) -Force | Out-Null
}
$app = Join-Path $Root 'app'
if ($Go -eq 'go' -and -not (Get-Command go -ErrorAction SilentlyContinue)) {
    if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne 'X64') {
        throw 'Install a native Go toolchain on this architecture and pass -Go.'
    }
    $toolsDir = Join-Path $Root 'build-tools'
    $versionDir = Join-Path $toolsDir 'go1.27.4'
    $Go = Join-Path $versionDir 'go/bin/go.exe'
    if (-not (Test-Path -LiteralPath $Go)) {
        New-Item -ItemType Directory -Force -Path $toolsDir | Out-Null
        $stage = Join-Path $toolsDir ([guid]::NewGuid().ToString())
        New-Item -ItemType Directory -Path $stage | Out-Null
        $archive = Join-Path $stage 'toolchain.zip'
        $url = 'https://go.dev/dl/go1.27.4.windows-amd64.zip'
        curl.exe --fail --silent --show-error --location --retry 2 --max-time 240 --output $archive $url
        Check-Exit
        if ((Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash -ne '178ab98950ac69ab25069307dc6ade79f3816e414cce95b4da166a115cde1e7e') {
            throw 'Go toolchain checksum mismatch'
        }
        tar.exe -xf $archive -C $stage
        Check-Exit
        Remove-Item -LiteralPath $archive
        # Both literal paths belong to the private build directory created above.
        Rename-Item -LiteralPath $stage -NewName 'go1.27.4'
    }
}
Push-Location (Join-Path $repo 'bridge')
try {
    & $Go build -trimpath -o (Join-Path $app 'bridge.exe') .
    Check-Exit
} finally { Pop-Location }
New-Item -ItemType Directory -Path (Join-Path $app 'monitor') -Force | Out-Null
Get-ChildItem (Join-Path $repo 'monitor') -File | Where-Object { $_.Extension -in '.py','.sql','.html' } |
    Copy-Item -Destination (Join-Path $app 'monitor')
Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'service.ps1') -Destination $app
py -3.11 -m venv (Join-Path $Root 'venv')
Check-Exit
& (Join-Path $Root 'venv/Scripts/python.exe') -m pip install -r (Join-Path $repo 'requirements-audio.txt')
Check-Exit
Write-Output "Backend installed at $Root"
