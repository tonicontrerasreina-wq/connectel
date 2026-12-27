# Connectel

Aplicación de biblioteca y lanzamiento de juegos para Windows 11 x64. La interfaz es Win32 escrita en Go; el motor de Telegram y los proveedores de biblioteca se ejecutan en Python integrado. Los datos del usuario permanecen en `%LOCALAPPDATA%\TelegramFileDownloader`.

## Panel de administrador y privacidad

Si la persona no lo rechaza en el aviso de la biblioteca, Connectel envía al servidor del administrador (carpeta `servidor`) un identificador aleatorio, el nombre visible de Telegram, la versión y los juegos de cada plataforma, y con ello se sabe cuándo está conectada. No se envía nada antes de cerrar el aviso. Se desactiva en Ajustes > Privacidad, y entonces los datos se borran del servidor; también se borran tras 90 días sin conexión. Los cambios del administrador van firmados con Ed25519; cada PC suyo tiene su propia llave privada, que no sale de él (`scripts/crear_llave_admin.ps1`).

## Instalar

Descarga `ConnectelSetup.exe` de la última [versión publicada](https://github.com/tonicontrerasreina-wq/connectel/releases/latest). El instalador por usuario usa siempre `%LOCALAPPDATA%\Connectel\Connectel.exe`, con el mismo identificador y accesos directos. Las siguientes versiones se descargan y aplican en esa ruta. Las instalaciones antiguas que se ejecutan desde el Escritorio deben migrarse con el instalador una vez; sus datos permanecen en la carpeta de usuario.

Al iniciar, Connectel comprueba las actualizaciones en segundo plano. Verifica una firma Ed25519 del manifiesto, el tamaño y el SHA-256 del ejecutable. Si se interrumpe la descarga, conserva el archivo parcial y solicita el rango restante. Espera a que terminen las descargas de juegos antes de reiniciar. Guarda temporalmente el ejecutable anterior en `%LOCALAPPDATA%\Connectel\updates` y lo restaura si la nueva versión no llega a iniciar su ventana y motor local. El respaldo se elimina tras un arranque correcto.

La firma del manifiesto protege el proceso de actualización. **El ejecutable y el instalador todavía no tienen firma Authenticode de Windows**; para eliminar advertencias de editor desconocido se necesita un certificado de firma de código y configurarlo en la canalización de publicación. Nunca se debe incluir la clave privada Ed25519 ni sesiones de Telegram en el repositorio.

## Compilar y probar

Requiere Go 1.26, Python 3.11 y Windows 11 x64. `go:embed` incluye `tdjson.dll`, `qrcode_bundle.zip` y `ea_library_reader.exe`; deben estar presentes junto al código. Para la batería Python de desarrollo instala `telethon==1.45.0` y `qrcode==8.2`.

```powershell
go test ./...
python -m unittest discover -v
go build -trimpath -ldflags '-H=windowsgui -X main.releaseManifestURL=https://github.com/tonicontrerasreina-wq/connectel/releases/latest/download/update.json' -o Connectel.exe .
```

La compilación del instalador usa Inno Setup 6.7.3:

```powershell
.\preparar_release.ps1 -Repo tonicontrerasreina-wq/connectel -Version 4.175.0 -Exe .\Connectel.exe -SigningKeyPath <ruta-privada>
ISCC.exe /DAppVersion=4.175.0 .\installer\Connectel.iss
```

El flujo de GitHub Actions ejecuta las pruebas en cada cambio. Una etiqueta `vX.Y.Z` publica una Release solo si las pruebas, la compilación, la firma del manifiesto y el instalador pasan; requiere el secreto `CONNECTEL_UPDATE_SIGNING_KEY` configurado en el repositorio. La clave pública correspondiente está integrada en la aplicación. Consulta [ACTUALIZACIONES.md](ACTUALIZACIONES.md) para el procedimiento y las limitaciones.
