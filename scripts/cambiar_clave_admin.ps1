# Cambia la contrasena del panel de administrador en este PC.
# La llave es la misma, asi que no hay que tocar Connectel ni el servidor.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security
$ruta = Join-Path $env:APPDATA 'TelegramFileDownloader\admin.key'
if (-not (Test-Path -LiteralPath $ruta)) { throw "Este PC no tiene llave de administrador: $ruta" }

function Leer([string]$texto) {
    # Connectel tambien quita los espacios de los extremos.
    (New-Object System.Net.NetworkCredential('', (Read-Host $texto -AsSecureString))).Password.Trim()
}
function Derivar([string]$clave, [byte[]]$sal) {
    $k = New-Object System.Security.Cryptography.Rfc2898DeriveBytes($clave, $sal, 600000, [System.Security.Cryptography.HashAlgorithmName]::SHA256)
    try { return , $k.GetBytes(32) } finally { $k.Dispose() }
}

$f = [IO.File]::ReadAllText($ruta) | ConvertFrom-Json
$actual = Leer 'Contrasena actual'
try { $semilla = [System.Security.Cryptography.ProtectedData]::Unprotect([Convert]::FromBase64String($f.data), (Derivar $actual ([Convert]::FromBase64String($f.salt))), 'CurrentUser') }
catch { throw 'Contrasena actual incorrecta. No se ha cambiado nada.' }

$nueva = Leer 'Contrasena nueva'
if ($nueva.Length -lt 4 -or $nueva.Length -gt 128) { throw 'Debe tener entre 4 y 128 caracteres. No se ha cambiado nada.' }
if ($nueva -cne (Leer 'Repite la contrasena nueva')) { throw 'Las contrasenas no coinciden. No se ha cambiado nada.' }

$sal = New-Object byte[] 16
$azar = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$azar.GetBytes($sal); $azar.Dispose()
$datos = [System.Security.Cryptography.ProtectedData]::Protect($semilla, (Derivar $nueva $sal), 'CurrentUser')
$json = @{ salt = [Convert]::ToBase64String($sal); data = [Convert]::ToBase64String($datos) } | ConvertTo-Json -Compress
[IO.File]::WriteAllText("$ruta.tmp", $json)   # UTF-8 sin BOM
Move-Item -LiteralPath "$ruta.tmp" -Destination $ruta -Force
Write-Host 'Contrasena cambiada en este PC.'
