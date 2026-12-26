//go:build windows

package main

type vaultGuide struct {
	label, url string
	steps      []string
}

var vaultGuides = map[string]vaultGuide{
	"telegram": {"Obtener API ID y hash", "https://my.telegram.org/apps", []string{
		"Activa Telegram en Ajustes. No necesitas instalar Telegram Desktop; Connectel se conecta por su cuenta y guarda tu sesión solo en tu perfil de Windows.",
		"Abre my.telegram.org, entra con tu teléfono y el código que recibas en Telegram. Elige API development tools y crea una aplicación.",
		"Copia tu API ID y API hash. En Connectel, pulsa Conectar Telegram, pega ambos datos y continúa.",
		"En Telegram del móvil, abre Ajustes → Dispositivos → Vincular dispositivo y escanea el código QR de Connectel.",
		"Connectel viene preparado para @connectel_telegram y el tema juegos. Si eliges otro canal público, pega su @usuario o enlace t.me; no hace falta unirse al canal.",
		"Pulsa Elegir chat y tema y guarda. Si el canal es privado, tu cuenta sí debe tener acceso. Espera a que termine de buscar los archivos.",
		"En Ajustes → Carpetas de juegos, elige dónde guardar las descargas y dónde buscar juegos descomprimidos.",
		"Extrae cada juego en una subcarpeta con su nombre. Si usa instalador, selecciona una subcarpeta de la ubicación de juegos instalados.",
	}},
	"steam": {"Descargar Steam", "https://store.steampowered.com/about/", []string{
		"Instala Steam e inicia sesión con la cuenta que tiene tus juegos.",
		"Activa Steam en Vault y pulsa Detectar Steam. Después puedes usar Actualizar biblioteca.",
		"Vault usa la biblioteca disponible de tu cuenta y los datos locales de Steam.",
	}},
	"epic": {"Descargar Epic Games", "https://store.epicgames.com/es-ES/download", []string{
		"Instala Epic Games Launcher e inicia sesión con la cuenta que tiene tus juegos.",
		"En Ajustes, activa Epic Games y pulsa Conectar Epic. Inicia sesión en la página oficial que se abre.",
		"La página mostrará un texto con authorizationCode. Copia solo el código que aparece después de los dos puntos, sin comillas.",
		"Vuelve a Connectel, pega el código en el campo y pulsa Confirmar código de Epic.",
		"Espera a que se sincronice la biblioteca. Si el código caduca, pulsa Conectar Epic y obtén otro.",
	}},
	"folders": {"", "", []string{
		"Abre Ajustes → Carpetas de juegos. Pulsa Cambiar junto a la ubicación que quieras configurar.",
		"Descargas de Telegram guarda los nuevos archivos. Las descargas en curso terminan en su ubicación original.",
		"Para un juego portátil, extrae los archivos en una subcarpeta con el nombre del juego dentro de Juegos de carpeta.",
		"Si usa instalador, selecciona como destino una subcarpeta de Juegos instalados con instalador.",
		"Connectel busca el ejecutable dentro de las subcarpetas. Cuando lo encuentra, aparece Jugar.",
		"Si hay varias opciones o la carpeta tiene otro nombre, abre la ficha del juego y pulsa Elegir ejecutable. Después podrás cambiarlo o quitarlo ahí mismo.",
	}},
	"ubisoft": {"Descargar Ubisoft Connect", "https://www.ubisoft.com/en-gb/ubisoft-connect/download", []string{
		"Instala Ubisoft Connect PC e inicia sesión.",
		"Abre Biblioteca en Ubisoft Connect para que el cliente actualice sus datos locales.",
		"Activa Ubisoft en Vault y pulsa Actualizar biblioteca. Si faltan títulos, abre Diagnóstico Ubisoft.",
	}},
	"ea": {"Descargar EA app", "https://www.ea.com/es/ea-app", []string{
		"Instala EA app, inicia sesión y espera a que se cargue Biblioteca.",
		"Activa EA en Vault y pulsa Sincronizar EA app.",
		"Si falta un juego, vuelve a abrir Biblioteca en EA app y consulta Diagnóstico EA desde Vault.",
	}},
	"microsoft": {"Abrir página de Xbox para PC", "https://www.xbox.com/es-ES/apps/xbox-app-on-pc", []string{
		"Abre Microsoft Store o Xbox en Windows e inicia sesión con tu cuenta de Microsoft.",
		"Instala los juegos que quieras detectar y activa Microsoft Store en Vault.",
		"Pulsa Actualizar biblioteca. La detección usa los juegos compatibles instalados en este PC.",
	}},
	"minecraft": {"Descargar Prism para Windows", "https://prismlauncher.org/download/windows/", []string{
		"Instala Minecraft Launcher y abre Java o Bedrock una vez. Después activa Minecraft Launcher en Vault.",
		"Para jugar Java desde Vault, instala Prism e inicia sesión allí con tu cuenta de Minecraft.",
		"En Prism, pulsa Añadir instancia. Escoge la versión de Minecraft y el cargador, por ejemplo Fabric o NeoForge. Crea una instancia por cargador.",
		"Ponle el mismo nombre que al perfil de Vault, por ejemplo Fabric 26.3. Prism descarga los archivos necesarios en el primer arranque.",
		"Para instalar mods, abre Editar → Mods. Añade los archivos .jar o descárgalos desde Prism. Usa mods compatibles con la versión y el cargador.",
		"En Vault, usa Cambiar perfil para dejar esa instancia como predeterminada y pulsa Jugar. Abrir Prism sirve para editarla.",
	}},
}

var vaultGuidesEnglish = map[string][]string{
	"telegram":  {"Enable Telegram in Settings. You can reuse an existing Connectel session on this PC.", "Sign in at my.telegram.org, open API development tools and create an application to get your API ID and API hash.", "Select Connect Telegram, save those details and scan the QR code in Telegram → Settings → Devices.", "Under Choose chat and topic, enter their exact names. Link the native download engine from Settings if desired."},
	"steam":     {"Install Steam and sign in with the account that owns your games.", "Enable Steam in Connectel and select Detect Steam. You can then refresh the library.", "Connectel uses your available account library and local Steam data."},
	"epic":      {"Install Epic Games Launcher and sign in to your library account.", "Enable Epic in Connectel, select Connect Epic and authorize access on the official page.", "Copy only the authorizationCode value, return to Settings, paste it into the field and select Confirm Epic code."},
	"ubisoft":   {"Install Ubisoft Connect PC and sign in.", "Open Library in Ubisoft Connect so the client updates its local data.", "Enable Ubisoft in Connectel and refresh the library. If games are missing, open Ubisoft diagnostics."},
	"ea":        {"Install EA app, sign in and wait for your library to load.", "Enable EA in Connectel and select Sync EA app.", "If a game is missing, reopen the EA app library and check EA diagnostics in Connectel."},
	"microsoft": {"Open Microsoft Store or Xbox on Windows and sign in to your Microsoft account.", "Install the games you want to detect and enable Microsoft Store in Connectel.", "Refresh the library. Detection uses compatible games installed on this PC."},
	"minecraft": {"Install Minecraft Launcher and open Java or Bedrock once, then enable Minecraft Launcher in Connectel.", "To play Java from Connectel, install Prism and sign in there with your Minecraft account.", "In Prism, select Add Instance. Choose the Minecraft version and a loader such as Fabric or NeoForge. Create one instance per loader.", "Give it the same name as the Connectel profile, for example Fabric 26.3. Prism downloads required files on first launch.", "To install mods, open Edit → Mods. Add .jar files or download them in Prism. Use mods compatible with your version and loader.", "In Connectel, use Change profile to make that instance the default, then select Play. Open Prism to edit it."},
}
