param(
    [Parameter(Position = 0)]
    [string] $Repository = 'CodexDLC/codex-orchestrator',
    [string] $Tag,
    [string] $CodexHome
)

$ErrorActionPreference = 'Stop'
if ($Repository -cnotmatch '^[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?/[A-Za-z0-9._-]+$' -or ($Repository.Split('/')[1] -in @('.', '..'))) {
    throw 'Repository must be OWNER/REPO.'
}
if ($PSBoundParameters.ContainsKey('Tag') -and [string]::IsNullOrWhiteSpace($Tag)) {
    throw 'Release tag must not be empty.'
}
if ([string]::IsNullOrWhiteSpace($Tag)) {
    $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repository/releases/latest" -Headers @{ 'User-Agent' = 'codex-orchestrator-installer' }
    $Tag = $release.tag_name
}
if ($Tag -cnotmatch '^v[A-Za-z0-9._-]+$') {
    throw 'Release tag must begin with v and contain only letters, digits, dot, underscore or hyphen.'
}
$arch = switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
    'X64' { 'amd64' }
    'Arm64' { 'arm64' }
    default { throw 'Unsupported Windows architecture.' }
}
$archive = "codex-orch-windows-$arch.zip"
$tempDir = Join-Path ([System.IO.Path]::GetTempPath()) ('codex-orch-' + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tempDir -ErrorAction Stop | Out-Null
try {
    $baseUrl = "https://github.com/$Repository/releases/download/$Tag"
    $checksumFile = Join-Path $tempDir 'SHA256SUMS'
    $archiveFile = Join-Path $tempDir $archive
    Invoke-WebRequest -Uri "$baseUrl/SHA256SUMS" -OutFile $checksumFile -UseBasicParsing
    Invoke-WebRequest -Uri "$baseUrl/$archive" -OutFile $archiveFile -UseBasicParsing
    $records = @(Get-Content -LiteralPath $checksumFile | Where-Object { $_ -match ('\s+' + [regex]::Escape($archive) + '$') })
    if ($records.Count -ne 1 -or $records[0] -cnotmatch ('^([0-9a-fA-F]{64})\s+' + [regex]::Escape($archive) + '$')) {
        throw 'Missing, duplicate, or malformed archive checksum.'
    }
    $expected = $Matches[1]
    $actual = (Get-FileHash -LiteralPath $archiveFile -Algorithm SHA256).Hash
    if ($actual -ine $expected) { throw 'Archive checksum mismatch.' }
    Expand-Archive -LiteralPath $archiveFile -DestinationPath $tempDir
    $binary = Join-Path $tempDir 'codex-orch.exe'
    if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) { throw 'Archive does not contain codex-orch.exe.' }
    $nativeArgs = @('install', '--yes')
    if ($CodexHome) { $nativeArgs += @('--codex-home', $CodexHome) }
    & $binary @nativeArgs
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
finally {
    Remove-Item -LiteralPath $tempDir -Recurse -Force -ErrorAction SilentlyContinue
}
