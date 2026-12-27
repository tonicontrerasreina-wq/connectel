# Crea la llave de administrador de este PC y muestra su clave publica.
# La llave privada no sale del PC: queda cifrada con la cuenta de Windows y la
# contrasena. No sirve hasta anadir la clave publica a adminPublicKeys
# (admin_remote_windows.go) y a ADMIN_KEY (servidor/wrangler.toml).
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Security
Add-Type -ReferencedAssemblies System.Numerics -TypeDefinition @'
using System;
using System.Numerics;
using System.Security.Cryptography;

// Clave publica Ed25519 de una semilla (RFC 8032), que .NET no incluye.
public static class ConnectelEd25519 {
    static readonly BigInteger P = BigInteger.Pow(2, 255) - 19;
    static readonly BigInteger D = Mod(-121665 * Inv(121666));

    static BigInteger Mod(BigInteger a) { a %= P; return a.Sign < 0 ? a + P : a; }
    static BigInteger Inv(BigInteger a) { return BigInteger.ModPow(a, P - 2, P); }

    static BigInteger[] Add(BigInteger[] p, BigInteger[] q) {
        BigInteger a = Mod((p[1] - p[0]) * (q[1] - q[0])), b = Mod((p[1] + p[0]) * (q[1] + q[0]));
        BigInteger c = Mod(2 * p[3] * q[3] * D), d = Mod(2 * p[2] * q[2]);
        BigInteger e = b - a, f = d - c, g = d + c, h = b + a;
        return new BigInteger[] { Mod(e * f), Mod(g * h), Mod(f * g), Mod(e * h) };
    }

    public static byte[] PublicKey(byte[] seed) {
        byte[] hash, scalar = new byte[33];
        using (SHA512 sha = SHA512.Create()) hash = sha.ComputeHash(seed);
        Array.Copy(hash, scalar, 32);
        scalar[0] &= 248; scalar[31] &= 127; scalar[31] |= 64;
        BigInteger n = new BigInteger(scalar);
        BigInteger x = BigInteger.Parse("15112221349535400772501151409588531511454012693041857206046113283949847762202");
        BigInteger y = Mod(4 * Inv(5));
        BigInteger[] q = { 0, 1, 1, 0 }, b = { x, y, 1, Mod(x * y) };
        while (n.Sign > 0) {
            if (!n.IsEven) q = Add(q, b);
            b = Add(b, b);
            n >>= 1;
        }
        BigInteger z = Inv(q[2]);
        byte[] raw = Mod(q[1] * z).ToByteArray(), result = new byte[32];
        Array.Copy(raw, result, Math.Min(raw.Length, 32));
        if (!Mod(q[0] * z).IsEven) result[31] |= 128;
        return result;
    }
}
'@

$ruta = Join-Path $env:APPDATA 'TelegramFileDownloader\admin.key'
if (Test-Path -LiteralPath $ruta) { throw "Este PC ya tiene una llave y no se ha tocado: $ruta" }

function Leer([string]$texto) {
    # Connectel tambien quita los espacios de los extremos.
    (New-Object System.Net.NetworkCredential('', (Read-Host $texto -AsSecureString))).Password.Trim()
}
$clave = Leer 'Contrasena para entrar al panel en este PC (minimo 12 caracteres)'
if ($clave.Length -lt 12 -or $clave.Length -gt 128) { throw 'La contrasena debe tener entre 12 y 128 caracteres.' }
if ($clave -cne (Leer 'Repite la contrasena')) { throw 'Las contrasenas no coinciden.' }

$semilla = New-Object byte[] 32
$sal = New-Object byte[] 16
$azar = [System.Security.Cryptography.RandomNumberGenerator]::Create()
$azar.GetBytes($semilla); $azar.GetBytes($sal); $azar.Dispose()

# El mismo formato que createAdminKey en admin_llave_windows.go.
$k = New-Object System.Security.Cryptography.Rfc2898DeriveBytes($clave, $sal, 600000, [System.Security.Cryptography.HashAlgorithmName]::SHA256)
$datos = [System.Security.Cryptography.ProtectedData]::Protect($semilla, $k.GetBytes(32), 'CurrentUser')
$k.Dispose()
[void](New-Item -ItemType Directory -Force -Path (Split-Path $ruta))
$json = @{ salt = [Convert]::ToBase64String($sal); data = [Convert]::ToBase64String($datos) } | ConvertTo-Json -Compress
[IO.File]::WriteAllText($ruta, $json)   # UTF-8 sin BOM

Write-Host 'Llave creada. Clave PUBLICA de este PC (se puede compartir):'
Write-Output ([Convert]::ToBase64String([ConnectelEd25519]::PublicKey($semilla)))
