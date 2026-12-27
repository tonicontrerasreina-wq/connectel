//go:build windows

package main

import (
	"strings"
	"sync/atomic"
	"unsafe"
)

// Metadata workers read their language separately from mutable UI preferences.
var metadataEnglish atomic.Bool

var englishUI = strings.NewReplacer(
	"Mi PC", "My PC", "Cambiar ejecutable", "Change executable", "Elegir uno nuevo", "Choose a new one", "Quitar ejecutable", "Remove executable", "Este juego ya no tiene ejecutable. El archivo sigue en tu disco.", "This game no longer has an executable. The file is still on your disk.", "Añadir de mi PC", "Add from my PC", "Anclar a la barra", "Pin to the sidebar", "Soltar de la barra", "Unpin from the sidebar", "Juegos de mi PC", "Games on my PC", "Añadir un juego de mi PC", "Add a game from my PC", "Quitar de Connectel", "Remove from Connectel", "Nombre del juego", "Name of the game",
	"Favoritos", "Favourites", "☆ Favorito", "☆ Favourite", "★ En favoritos", "★ Favourite", "Colecciones", "Collections", "Juegos ocultos", "Hidden games", "Añadir a favoritos", "Add to favourites", "Quitar de favoritos", "Remove from favourites", "Ocultar juego", "Hide game", "Volver a mostrar", "Show again", "Nueva colección", "New collection", "Cambiar el nombre", "Rename", "Eliminar esta colección", "Delete this collection", "Atajos de teclado", "Keyboard shortcuts",
	"Selecciona una plataforma para conectarla o consultar sus pasos.", "Choose a platform to connect it or see setup instructions.",
	"Configura Connectel", "Set up Connectel",
	"Elige tus plataformas. Selecciona un nombre para ver cómo conectarla.", "Choose your platforms. Select one to see how to connect it.",
	"Estantería", "Shelf", "Cuadrícula", "Grid", "Todos los juegos", "All games", "Todo en ", "All in ", "Descargas de Telegram", "Telegram downloads", "Tus juegos de Telegram todavía se están cargando.", "Your Telegram games are still loading.", "Estado", "Status", "Acerca del juego", "About this game", "Plataforma", "Platform", "Géneros", "Genres", "Jugado", "Played", "Última vez", "Last played", "Lanzamiento", "Release", "Desarrollador", "Developer", "Sin instalar", "Not installed", "Hoy", "Today", "Ayer", "Yesterday", "Esta semana", "This week", "Buscando información del juego…", "Looking for game information…", "Ver juegos de Telegram", "Browse Telegram games", "Conecta Telegram en Ajustes para ver los juegos que puedes descargar.", "Connect Telegram in Settings to see the games you can download.", "Abrir ajustes", "Open settings", "Puedes empezar por uno de estos", "You could start with one of these", "Ver más", "Show more", "Ver menos", "Show less", "Otros juegos de ", "More games from ", "Otros juegos", "More games", "Descubrir", "Discover", "Actualizar", "Refresh", "▶ Ver vídeo", "▶ Watch video", "listo para jugar", "ready to play", "Descargas", "Downloads", "No hay descargas ahora mismo", "No downloads right now",
	"Elige un juego de Telegram y pulsa Descargar. Aquí verás cómo avanza.", "Choose a Telegram game and select Download. Its progress will appear here.",
	"Ordenar juegos:", "Sort games:", "Idioma:", "Language:",
	"Instalados primero", "Installed first", "No instalados primero", "Not installed first", "Tiempo de juego", "Play time", "Predeterminado", "Default", "Plataforma", "Platform", "Nombre", "Name",
	"Cómo conectar ", "How to connect ", "Conectar ", "Connect ", "Reconectar ", "Reconnect ", "Activar ", "Enable ", "Actualizar biblioteca", "Refresh library", "Carpeta de descargas", "Downloads folder", "Diagnóstico", "Diagnostics", "Detectar ", "Detect ", "Sincronizar ", "Sync ",
	"Desactivado", "Disabled", "✓ Activado", "✓ Enabled", "← Atrás", "← Back", "← Volver", "← Back", "← Juegos", "← Games", "· Inicio", "· Home", "Ajustes", "Settings", "Biblioteca", "Library", "Todos", "All",
	"Cambiar perfil", "Change profile", "Elegir perfil", "Choose profile", "Buscar en otra carpeta", "Browse another folder", "Abrir instalador", "Open installer", "Descargar juego", "Download game", "Descargar", "Download", "Desinstalar", "Uninstall", "Instalar", "Install", "Jugar", "Play", "Ver archivos", "View files", "Guardar", "Save", "Cancelar", "Cancel", "Continuar", "Continue", "Reintentar", "Retry", "Volver", "Back",
	"No instalados", "Not installed", "Instalado", "Installed", "Disponible", "Available", "Comprobando…", "Checking…", "Sincronizando…", "Syncing…", "archivos", "files", "juegos", "games", "No hay", "There are no", "Todavía no se han encontrado videojuegos.", "No games found yet.",
	"VIDEOJUEGO", "GAME", "En tu biblioteca", "In your library", "Buscar en la biblioteca…", "Search your library…", "Buscando imágenes del juego…", "Searching for game images…", "No se han encontrado imágenes verificadas", "No verified images found", "Cargando imagen…", "Loading image…", "Reintentar búsqueda", "Retry search",
	"Acerca del juego", "About the game", "TU BIBLIOTECA", "YOUR LIBRARY", "Buscar en Google", "Search Google", "Buscando la descripción y las imágenes automáticamente…", "Searching for the description and images…", "No se ha encontrado una ficha que coincida con este título. Puedes buscarlo en Google con el botón superior. Tus opciones de instalación y descarga siguen disponibles.", "No matching game details were found. You can search Google using the button above. Your install and download options are still available.",
	"Configura tu API ID y API hash, inicia sesión con el QR y elige el chat y el tema. Si este PC ya tiene una sesión, Vault la reutiliza.", "Set up your API ID and API hash, sign in with the QR code, and choose the chat and topic. An existing session on this PC will be reused.",
	"Abre Steam e inicia sesión en tu cuenta. Vault detecta la instalación y consulta los datos de la biblioteca disponibles.", "Open Steam and sign in. Connectel detects your installation and available library data.",
	"Inicia sesión en la página de Epic. Cuando se abra la página con el código, copia el valor de authorizationCode sin las comillas. Pégalo aquí y pulsa Confirmar código de Epic.", "Sign in to Epic. On the code page, copy authorizationCode without quotation marks, paste it here, and confirm the Epic code.",
	"Abre Ubisoft Connect, inicia sesión y entra en Biblioteca. Después pulsa Actualizar biblioteca.", "Open Ubisoft Connect, sign in and open your library. Then refresh the library.",
	"Abre EA app con tu cuenta y pulsa Sincronizar EA app. Deja que EA cargue su biblioteca.", "Open EA app, sign in, and select Sync EA app. Wait for your library to load.",
	"Instala tus videojuegos desde Microsoft Store o Xbox en Windows. Vault detecta las instalaciones compatibles.", "Install games from Microsoft Store or Xbox on Windows. Connectel detects compatible installations.",
	"Abre el launcher oficial para que Vault detecte Java y Bedrock. Para jugar Java desde Vault, configura tu cuenta y tus instancias en Prism Launcher.", "Open the official launcher to detect Java and Bedrock. To play Java, set up your account and instances in Prism Launcher.",
	"Descargando", "Downloading", "Descomprimiendo", "Extracting", "Descarga pausada", "Download paused", "Descarga terminada", "Download finished", "Descarga completada", "Download completed", "Descarga cancelada", "Download cancelled", "Error al descargar", "Download failed", "Error en la descarga", "Download failed", "Preparando descarga…", "Preparing download…",
	"Descargar ya", "Download now", "En cola", "Queued", "en cola", "queued", "Añadido a la cola de descargas", "Added to the download queue", "Al cerrar: automático", "On close: automatic", "Al cerrar: a la bandeja", "On close: to the tray", "Al cerrar: salir", "On close: exit", "Seguir en la bandeja solo si hay descargas", "Stay in the tray only while downloading", "Seguir siempre en la bandeja", "Always stay in the tray", "Cerrar Connectel del todo", "Exit Connectel", "Abrir Connectel", "Open Connectel", "Ver descargas", "View downloads", "Salir", "Exit", "La descarga continúa", "The download continues", "Connectel sigue abierto aquí", "Connectel is still open here", "Pulsa este icono para volver a la ventana.", "Select this icon to return to the window.",
	"Pausar", "Pause", "Reanudar", "Resume", "Ver juego", "View game", "Abrir carpeta", "Open folder", "Terminadas", "Finished", "Quitar todas", "Clear all", "Descarga quitada de la lista", "Download removed from the list", "Descargas terminadas quitadas de la lista", "Finished downloads removed from the list", "Queda menos de un minuto", "Less than a minute left",
	"Abrir", "Open", "Elegir", "Choose", "Favorito", "Favourite", "Imágenes", "Pictures",
)

func translateUI(s string) string {
	if vaultPrefs.Language != "en" {
		return s
	}
	return englishUI.Replace(s)
}

func chooseLanguage(bounds rect) {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	for i, label := range []string{"Español", "English"} {
		flags := uintptr(0)
		if i == 0 && vaultPrefs.Language != "en" || i == 1 && vaultPrefs.Language == "en" {
			flags = 8
		}
		user32.NewProc("AppendMenuW").Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(utf16(label))))
	}
	anchor := point{X: bounds.Left, Y: bounds.Bottom}
	user32.NewProc("ClientToScreen").Call(mainHWND, uintptr(unsafe.Pointer(&anchor)))
	chosen, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x100, intptr32(anchor.X), intptr32(anchor.Y), 0, mainHWND, 0)
	if chosen != 1 && chosen != 2 {
		return
	}
	next := vaultPrefs
	next.Language = "es"
	if chosen == 2 {
		next.Language = "en"
	}
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	metadataEnglish.Store(next.Language == "en")
	for key, card := range staticGameCards {
		card.close()
		delete(staticGameCards, key)
	}
	setCue(searchHWND, translateUI("Buscar en la biblioteca…"))
	pInvalidateRect.Call(searchHWND, 0, 1)
	pInvalidateRect.Call(mainHWND, 0, 0)
}
