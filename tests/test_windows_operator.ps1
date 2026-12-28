param([string]$Go = 'go')
$ErrorActionPreference = 'Stop'
$repo = Split-Path $PSScriptRoot -Parent
$root = Join-Path ([IO.Path]::GetTempPath()) ('test operator ' + [Guid]::NewGuid())
try {
    $app = Join-Path $root 'app'
    New-Item -Path $app -ItemType Directory -Force | Out-Null
    $env:WDM_TEST_ROOT = $root
    & $Go build -o (Join-Path $app 'bridge.exe') (Join-Path $PSScriptRoot 'fixtures/windows-operator/main.go')
    if ($LASTEXITCODE -ne 0) { throw 'Cannot build mock bridge' }
    $service = Join-Path $app 'service.ps1'
    Copy-Item -LiteralPath (Join-Path $repo 'windows/service.ps1') -Destination $service
    $fixture = Join-Path $root 'private input.json'
    $body = '{"approval_id":"synthetic","phone":"12025550123","text":"' + [char]0x00E1 + '","attachment":{"name":"synthetic.pdf","mode":"document","sha256":"' + ('a' * 64) + '"}}'
    [IO.File]::WriteAllText($fixture, $body, [Text.UTF8Encoding]::new($false))
    $expected = (Get-FileHash -LiteralPath $fixture -Algorithm SHA256).Hash.ToLowerInvariant()
    foreach ($mode in @('send-approved','send-status','verify-group','recover-history')) {
        $cmd = 'powershell.exe -NoProfile -File "{0}" -Root "{1}" -Service {2} < "{3}"' -f $service, $root, $mode, $fixture
        $answer = & cmd.exe /d /c $cmd
        if ($LASTEXITCODE -ne 17 -or $answer -cne "$mode $expected") {
            throw "Operator command failed to preserve input bytes or bridge exit status: $mode (bridge exit: $LASTEXITCODE)"
        }
    }
    if (Test-Path -LiteralPath (Join-Path $root 'logs')) { throw 'Operator data must not enter service logs' }
} finally {
    Remove-Item -LiteralPath $root -Recurse -Force -ErrorAction SilentlyContinue
}
Write-Host 'Native Windows operator preserved attachment request bytes, private state, and native exit codes.'
exit 0
