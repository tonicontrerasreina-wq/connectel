TelegramVault v4.32 — Descarga directa desde la app (Windows x64)
=================================================================

NUEVO:
- Cada tarjeta de juego de Telegram tiene ahora un botón «Descargar».
  Al pulsarlo, TelegramVault descarga todos los archivos conocidos del juego
  DIRECTAMENTE desde la aplicación, sin abrir Telegram Desktop ni entrar
  en la carpeta del juego primero.
- Cada archivo dentro de la carpeta también tiene un botón «Descargar».
- Se muestra progreso, porcentaje, velocidad, archivo actual y errores.
- Dos clics seguidos sobre el mismo juego no arrancan dos transferencias ni
  escriben simultáneamente el mismo archivo.
- La descarga conserva nombres y multipartes, permite reanudar los rangos
  verificados y usa conexiones MTProto paralelas con Telethon para archivos
  grandes. cryptg (cifrado nativo) se intenta instalar automáticamente.
- Al pulsar Descargar NO se ejecuta ningún instalador de origen desconocido
  ni se extraen automáticamente gigabytes de archivos comprimidos.
- Steam, Epic, Ubisoft y EA permanecen integrados como en v4.31.

REQUISITOS:
- Windows x64. Cierra TelegramVault anterior antes de iniciar esta versión.
- Conectar Telegram una sola vez con api_id y api_hash de my.telegram.org
  (credenciales privadas). No se usa la sesión de Telegram Desktop.
- Cuenta con acceso al chat/canal de origen.

USO:
1. Ejecutar TelegramVault_v4.32.exe en Windows.
2. Ir a Telegram en la barra lateral. Esperar a que aparezcan los juegos.
3. Pulsar «Descargar» en la tarjeta del juego (o de cada archivo).
4. Seguir el progreso en la parte inferior derecha.
5. Usar «Abrir descargas» para localizar los ficheros terminados:
   %USERPROFILE%\Downloads\TelegramDescargas\<nombre del chat>\<juego>

VELOCIDAD REAL:
La aplicación hace la descarga dentro de TelegramVault, sin abrir Telegram
Desktop. Usa Telethon con varios rangos MTProto y aceleración cryptg cuando
está disponible. La velocidad sigue limitada por Telegram, la cuenta y la
conexión de red. No se afirma igualar el rendimiento de Telegram Desktop ni
se evita una limitación que imponga Telegram.

VALIDACIÓN:
- 41 pruebas automatizadas offline superadas (incluye botón y API de descarga).
- Compilado a PE32+ Windows x64 desde Go 1.23.2.
- No se ha verificado personalmente su ejecución en un Windows con una cuenta
  Telegram activa. No puede garantizarse velocidad en la cuenta del usuario.
