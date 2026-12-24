# Actualizaciones de Connectel

## Arquitectura

- Ruta pública estable: `%LOCALAPPDATA%\Connectel\Connectel.exe`.
- Identidad de Windows y accesos directos: `Connectel.Desktop`; AppId fijo de Inno Setup.
- Datos de biblioteca y Telegram: `%LOCALAPPDATA%\TelegramFileDownloader`, fuera de la carpeta de instalación.
- Descargas y recuperación: `%LOCALAPPDATA%\Connectel\updates`.
- Origen: última Release pública estable de `tonicontrerasreina-wq/connectel`, con `update.json` y `Connectel.exe`.
- Seguridad: HTTPS, manifiesto firmado con Ed25519, tamaño y SHA-256 del binario. La clave privada solo vive en un secreto de GitHub Actions; la pública está integrada en el cliente.

El cliente consulta al abrir y cada dos minutos. Descarga en segundo plano y espera a que terminen las descargas activas de juegos. Windows no permite sustituir un ejecutable que está en uso: un proceso auxiliar espera el cierre, sustituye el archivo en la misma ruta y reinicia. Guarda un respaldo en la caché privada y lo restaura si la nueva versión no confirma que su ventana y motor local han iniciado. Una descarga de actualización incompleta se reanuda con HTTP Range si el servidor lo admite.

## Publicar una versión

1. Actualizar `appVersion` en `main.go` y la versión de Python integrada si corresponde.
2. Ejecutar `go test ./...` y `python -m unittest discover -v` en Windows; compilar y abrir el ejecutable de prueba.
3. Subir el commit a `main`. Si `appVersion` es mayor que la última Release, GitHub Actions prueba, compila, firma el manifiesto, crea la etiqueta `vX.Y.Z` y publica la Release. También se puede publicar subiendo la etiqueta a mano. El secreto `CONNECTEL_UPDATE_SIGNING_KEY` debe contener la clave privada Ed25519 en base64, sin comillas ni saltos de línea.
4. Verificar la Release publicada, descargar `ConnectelSetup.exe` y comprobar una instalación y actualización real desde una versión anterior. No reemplazar la versión original que funciona hasta completar esa comprobación.

El workflow no publica si falta la clave, falla una prueba o el paquete no coincide con su SHA-256. El compilador de Inno Setup se descarga de la versión fijada y se verifica su hash.

## Límites actuales

- Los binarios no tienen firma Authenticode de Windows. Hace falta un certificado de firma de código y configurar `signtool` en CI. La firma Ed25519 del manifiesto **no** equivale a Authenticode.
- El workflow ya incluye la integración opcional de SignTool. Para futuras versiones, configura `CONNECTEL_AUTHENTICODE_PFX_B64` (PFX en base64) y `CONNECTEL_AUTHENTICODE_PASSWORD`. Si ambos están presentes, firma el EXE antes de generar su SHA-256 y firma el instalador antes de publicarlo; SignTool debe verificar ambos. Si faltan los dos, la Release se publica sin firma Authenticode y se declara explícitamente.
- La instalación desde el Escritorio no puede cambiar retroactivamente la ruta de un ejecutable antiguo: el usuario instala una vez `ConnectelSetup.exe`. La biblioteca, sesiones y ajustes se conservan en su carpeta de usuario.
- Si la comprobación de salud falla, el auxiliar intenta restaurar el ejecutable anterior y registra el motivo en `%LOCALAPPDATA%\Connectel\updates\ultimo-error.txt`. Si Windows impide la restauración, el archivo de respaldo permanece allí para recuperación manual.
- La primera instalación del runtime Python necesita red; una versión nueva puede tardar en confirmar su arranque si debe preparar ese runtime.
