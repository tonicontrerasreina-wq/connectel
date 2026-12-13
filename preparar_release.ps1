param(
    [Parameter(Mandatory = $true)][string]$Repo,
    [Parameter(Mandatory = $true)][string]$Version,
    [Parameter(Mandatory = $true)][string]$Exe,
    [Parameter(Mandatory = $true)][string]$SigningKeyPath,
    [string]$GoExe = 'go',
    [string]$Output = (Join-Path $PSScriptRoot 'release')
)

$ErrorActionPreference = 'Stop'
if ($Repo -notmatch '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$') {
    throw 'Repo debe tener la forma usuario/repositorio.'
}
if ($Version -notmatch '^\d+\.\d+\.\d+$') {
    throw 'Version debe tener la forma 4.155.0.'
}
$source = (Resolve-Path -LiteralPath $Exe).Path
if ([IO.Path]::GetExtension($source) -ne '.exe') {
    throw 'El archivo debe ser un .exe.'
}
$destination = [IO.Path]::GetFullPath($Output)
New-Item -ItemType Directory -Force -Path $destination | Out-Null
$binary = Join-Path $destination 'Connectel.exe'
Copy-Item -LiteralPath $source -Destination $binary -Force
$info = Get-Item -LiteralPath $binary
$hash = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash.ToLowerInvariant()
$manifest = [ordered]@{
    version = $Version
    url = "https://github.com/$Repo/releases/download/v$Version/Connectel.exe"
    sha256 = $hash
    size = $info.Length
    channel = 'stable'
    architecture = 'windows-amd64'
}
$manifestPath = Join-Path $destination 'update.json'
[IO.File]::WriteAllText($manifestPath, ($manifest | ConvertTo-Json -Compress), (New-Object System.Text.UTF8Encoding($false)))
Push-Location $PSScriptRoot
try {
    & $GoExe run ./cmd/update-sign -manifest $manifestPath -key $SigningKeyPath
    if ($LASTEXITCODE -ne 0) {
        throw 'No se pudo firmar el manifiesto de actualización.'
    }
    & $GoExe run ./cmd/update-sign -verify -manifest $manifestPath -public 'AebEOugzY8+VfOo5VtIg9DrHmy3v4EDW/sRpfDETwGw='
    if ($LASTEXITCODE -ne 0) {
        throw 'La firma no coincide con la clave pública integrada en Connectel.'
    }
} finally {
    Pop-Location
}
Write-Output "Archivos listos para GitHub Release v${Version}:"
Write-Output $binary
Write-Output $manifestPath
Write-Output "SHA-256: $hash"
Write-Output 'Sube los dos archivos como assets de una Release pública y márcala como Latest.'
