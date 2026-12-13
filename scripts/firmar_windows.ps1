param([Parameter(Mandatory = $true)][string]$FilePath)

$ErrorActionPreference = 'Stop'
$encoded = $env:CONNECTEL_AUTHENTICODE_PFX_B64
$password = $env:CONNECTEL_AUTHENTICODE_PASSWORD
if (-not $encoded -and -not $password) {
    Write-Output 'Authenticode no configurado: el binario permanecerá sin firma de Windows.'
    return
}
if (-not $encoded -or -not $password) {
    throw 'Configura ambos secretos CONNECTEL_AUTHENTICODE_PFX_B64 y CONNECTEL_AUTHENTICODE_PASSWORD.'
}
$target = (Resolve-Path -LiteralPath $FilePath).Path
$signTool = Get-ChildItem 'C:\Program Files (x86)\Windows Kits\10\bin' -Filter signtool.exe -Recurse -ErrorAction SilentlyContinue |
    Where-Object { $_.DirectoryName -match '\\x64$' } |
    Sort-Object FullName -Descending |
    Select-Object -First 1 -ExpandProperty FullName
if (-not $signTool) { throw 'No se encontró SignTool x64 del Windows SDK.' }
$temporary = Join-Path $env:RUNNER_TEMP ("connectel-code-sign-" + [guid]::NewGuid().ToString('N') + '.pfx')
$imported = @()
try {
    [IO.File]::WriteAllBytes($temporary, [Convert]::FromBase64String($encoded))
    $securePassword = ConvertTo-SecureString $password -AsPlainText -Force
    $imported = @(Import-PfxCertificate -FilePath $temporary -CertStoreLocation Cert:\CurrentUser\My -Password $securePassword)
    $certificate = $imported | Where-Object { $_.HasPrivateKey } | Select-Object -First 1
    if (-not $certificate -or -not $certificate.HasPrivateKey) { throw 'El certificado no tiene una clave privada utilizable.' }
    & $signTool sign /sha1 $certificate.Thumbprint /s My /fd SHA256 /tr http://timestamp.digicert.com /td SHA256 $target
    if ($LASTEXITCODE -ne 0) { throw "SignTool sign falló con código $LASTEXITCODE" }
    & $signTool verify /pa $target
    if ($LASTEXITCODE -ne 0) { throw "SignTool verify falló con código $LASTEXITCODE" }
    Write-Output "Firma Authenticode verificada: $([IO.Path]::GetFileName($target))"
} finally {
    foreach ($item in $imported) { Remove-Item -LiteralPath ("Cert:\CurrentUser\My\" + $item.Thumbprint) -ErrorAction SilentlyContinue }
    Remove-Item -LiteralPath $temporary -ErrorAction SilentlyContinue
}
