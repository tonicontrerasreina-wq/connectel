//go:build windows

package main

import (
	"errors"
	"slices"
	"strings"
)

// Favourites, collections and hidden games. They are stored by title, so the
// same game keeps its place on every platform.

type gameCollection struct {
	Name  string   `json:"name"`
	Games []string `json:"games"`
}

const (
	filterFavorites  = "favorites"
	filterHidden     = "hidden"
	collectionPrefix = "collection:"
)

var libraryListsRevision uint64 // The cached library views follow it.

func specialFilter(filter string) bool {
	return filter == filterFavorites || filter == filterHidden || strings.HasPrefix(filter, collectionPrefix)
}

// showsFavorites hides the entry of the sidebar until there is a favourite.
func showsFavorites(filter string) bool {
	return librarySourcesCache.counts[filterFavorites] > 0 || filter == filterFavorites
}

func groupKeys(g groupedFolder) []string {
	var keys []string
	for _, variant := range append([]gameFolder{g.gameFolder}, g.Variants...) {
		if key := gameGroupingKey(variant); key != "" && !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	return keys
}

func inList(list, keys []string) bool {
	return slices.ContainsFunc(keys, func(key string) bool { return slices.Contains(list, key) })
}

func collectionGames(name string) []string {
	for _, c := range vaultPrefs.Collections {
		if c.Name == name {
			return c.Games
		}
	}
	return nil
}

func shownInFilter(g groupedFolder, filter string) bool {
	keys := groupKeys(g)
	hidden := inList(vaultPrefs.Hidden, keys)
	switch {
	case filter == filterHidden:
		return hidden
	case hidden:
		return false
	case filter == filterFavorites:
		return inList(vaultPrefs.Favorites, keys)
	case strings.HasPrefix(filter, collectionPrefix):
		return inList(collectionGames(strings.TrimPrefix(filter, collectionPrefix)), keys)
	}
	return true
}

func libraryFilterLabel(filter string) string {
	switch {
	case filter == filterFavorites:
		return "Favoritos"
	case filter == filterHidden:
		return "Juegos ocultos"
	case strings.HasPrefix(filter, collectionPrefix):
		return strings.TrimPrefix(filter, collectionPrefix)
	}
	return providerLabel(filter)
}

func emptyFilterMessage(filter string) string {
	switch {
	case filter == filterFavorites:
		return "Aún no tienes favoritos. Añádelos desde el botón ⋯ de cada juego."
	case filter == filterHidden:
		return "No hay juegos ocultos."
	case filter == localSource:
		return "Arrastra aquí la carpeta de un juego, su archivo .exe o un acceso directo."
	case strings.HasPrefix(filter, collectionPrefix):
		return "Esta colección está vacía. Añade juegos desde el botón ⋯ de cada uno."
	}
	return ""
}

// saveLibraryLists stores a change of the lists and refreshes the library.
func saveLibraryLists(next vaultPreferences, message string) bool {
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return false
	}
	vaultPrefs = next
	libraryListsRevision++
	setActionResult(nil, message)
	return true
}

// keysOfGame returns every title under which the game of a card is known.
func keysOfGame(key string) []string {
	ns.RLock()
	folders := ns.Folders
	ns.RUnlock()
	for _, group := range groupedFolders(folders, "", "all") {
		if keys := groupKeys(group); slices.Contains(keys, key) {
			return keys
		}
	}
	return []string{key}
}

// toggled returns a new list, because the saved one may be in use. All the
// titles are kept, so the game is also found when only one platform is shown.
func toggled(list []string, keys []string) (result []string, added bool) {
	if inList(list, keys) {
		for _, key := range list {
			if !slices.Contains(keys, key) {
				result = append(result, key)
			}
		}
		return result, false
	}
	return append(slices.Clone(list), keys...), true
}

func toggleFavorite(key string) {
	next, added := vaultPrefs, false
	next.Favorites, added = toggled(vaultPrefs.Favorites, keysOfGame(key))
	message := "Quitado de favoritos"
	if added {
		message = "Añadido a favoritos"
	}
	if !saveLibraryLists(next, message) || len(next.Favorites) > 0 {
		return
	}
	// The last one is gone, and its entry of the sidebar with it.
	ns.Lock()
	if ns.Filter == filterFavorites {
		ns.Filter = "all"
		if detailGame == nil {
			ns.ScrollY = 0
		}
	}
	ns.Unlock()
}

func toggleHidden(key string) {
	next, added := vaultPrefs, false
	next.Hidden, added = toggled(vaultPrefs.Hidden, keysOfGame(key))
	message := "El juego vuelve a la biblioteca"
	if added {
		message = "Juego oculto. Lo encontrarás en Colecciones › Juegos ocultos"
	}
	saveLibraryLists(next, message)
}

func cloneCollections() []gameCollection {
	list := make([]gameCollection, len(vaultPrefs.Collections))
	for i, c := range vaultPrefs.Collections {
		list[i] = gameCollection{c.Name, slices.Clone(c.Games)}
	}
	return list
}

// organizeActions are the entries that every card adds to its menu.
func organizeActions(g gameFolder) []gameCardAction {
	key := gameGroupingKey(g)
	if key == "" {
		return nil
	}
	favorite, hide := "Añadir a favoritos", "Ocultar juego"
	if slices.Contains(vaultPrefs.Favorites, key) {
		favorite = "Quitar de favoritos"
	}
	if slices.Contains(vaultPrefs.Hidden, key) {
		hide = "Volver a mostrar"
	}
	return []gameCardAction{
		{label: favorite, key: "game_favorite", text: key},
		{label: "Colecciones…", key: "game_collections", text: key},
		{label: hide, key: "game_hide", text: key},
	}
}

// withOrganize keeps the options that remove a game at the end.
func withOrganize(menu []gameCardAction, g gameFolder) []gameCardAction {
	at := len(menu)
	for i, action := range menu {
		if action.danger {
			at = i
			break
		}
	}
	return slices.Concat(menu[:at], organizeActions(g), menu[at:])
}

func runOrganizeHit(h hitRect) bool {
	switch h.Key {
	case "game_favorite":
		toggleFavorite(h.Text)
	case "game_hide":
		toggleHidden(h.Text)
	case "game_collections":
		chooseGameCollections(h.Text, h.R)
	case "collection_toggle":
		toggleGameCollection(h.Text, h.Action)
	case "collection_new":
		askName("Nueva colección", "", func(name string) error { return createCollection(name, h.Action) })
	case "collection_rename":
		askName("Cambiar el nombre", h.Text, func(name string) error { return renameCollection(h.Text, name) })
	case "collection_delete":
		deleteCollection(h.Text)
	case "sidebar_pin":
		togglePinnedEntry(h.Text)
	default:
		return false
	}
	return true
}

func chooseGameCollections(key string, anchor rect) {
	keys := keysOfGame(key)
	var items []gameCardAction
	for _, c := range vaultPrefs.Collections {
		mark := "      "
		if inList(c.Games, keys) {
			mark = "✓  "
		}
		items = append(items, gameCardAction{label: mark + c.Name, key: "collection_toggle", text: c.Name, action: key})
	}
	openMenu(append(items, gameCardAction{label: "+  Nueva colección", key: "collection_new", action: key}), anchor)
}

func toggleGameCollection(name, key string) {
	next, added := vaultPrefs, false
	next.Collections = cloneCollections()
	for i := range next.Collections {
		if c := &next.Collections[i]; c.Name == name {
			c.Games, added = toggled(c.Games, keysOfGame(key))
		}
	}
	message := "Quitado de " + name
	if added {
		message = "Añadido a " + name
	}
	saveLibraryLists(next, message)
}

func validCollectionName(name, current string) error {
	if name == "" {
		return errors.New("Escribe un nombre para la colección.")
	}
	for _, c := range vaultPrefs.Collections {
		if strings.EqualFold(c.Name, name) && c.Name != current {
			return errors.New("Ya tienes una colección con ese nombre.")
		}
	}
	return nil
}

func createCollection(name, key string) error {
	if err := validCollectionName(name, ""); err != nil {
		return err
	}
	next := vaultPrefs
	created := gameCollection{Name: name}
	if key != "" {
		created.Games = keysOfGame(key)
	}
	next.Collections = append(cloneCollections(), created)
	next.CollectionsOpen = true // So it is seen in the sidebar.
	saveLibraryLists(next, "Colección "+name+" creada")
	if key == "" {
		showLibraryFilter(collectionPrefix + name)
	}
	return nil
}

func currentLibraryFilter() string {
	ns.RLock()
	defer ns.RUnlock()
	return ns.Filter
}

func showLibraryFilter(filter string) {
	scrollAnimating = false
	ns.Lock()
	ns.Filter, ns.Query, ns.ScrollY, ns.CurrentGame = filter, "", 0, ""
	ns.Unlock()
	setWindowText(searchHWND, "")
	layoutControls(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func renameCollection(old, name string) error {
	if err := validCollectionName(name, old); err != nil {
		return err
	}
	next := vaultPrefs
	next.Collections, next.PinnedEntries = cloneCollections(), slices.Clone(vaultPrefs.PinnedEntries)
	for i := range next.Collections {
		if next.Collections[i].Name == old {
			next.Collections[i].Name = name
		}
	}
	if at := slices.Index(next.PinnedEntries, collectionPrefix+old); at >= 0 {
		next.PinnedEntries[at] = collectionPrefix + name
	}
	if saveLibraryLists(next, "Nombre cambiado") && currentLibraryFilter() == collectionPrefix+old {
		showLibraryFilter(collectionPrefix + name)
	}
	return nil
}

func deleteCollection(name string) {
	if !askYesNo(mainHWND, "¿Quieres eliminar la colección "+name+"?\n\nLos juegos no se borran.") {
		return
	}
	next := vaultPrefs
	next.Collections = slices.DeleteFunc(cloneCollections(), func(c gameCollection) bool { return c.Name == name })
	next.PinnedEntries = slices.DeleteFunc(slices.Clone(vaultPrefs.PinnedEntries), func(key string) bool { return key == collectionPrefix+name })
	if saveLibraryLists(next, "Colección eliminada") && currentLibraryFilter() == collectionPrefix+name {
		showLibraryFilter("all")
	}
}

// ---- Name prompt ----------------------------------------------------------

var (
	promptHWND uintptr
	namePrompt struct {
		title        string
		button       string
		accept       func(string) error // Not nil while it is open.
		panel        rect
		save, cancel rect
	}
	pSetFocus = user32.NewProc("SetFocus")
)

func askName(title, value string, accept func(string) error) {
	askText(title, value, "Guardar", false, 32, accept)
}

func askText(title, value, button string, secret bool, limit int, accept func(string) error) {
	namePrompt.title, namePrompt.button, namePrompt.accept = title, button, accept
	pSendMessageW.Call(promptHWND, 0xC5, uintptr(limit), 0)            // EM_LIMITTEXT
	pSendMessageW.Call(promptHWND, 0xCC, uintptr(b2i(secret))*'●', 0) // EM_SETPASSWORDCHAR
	setWindowText(promptHWND, value)
	layoutControls(mainHWND)
	pSetFocus.Call(promptHWND)
	pSendMessageW.Call(promptHWND, 0xB1, 0, ^uintptr(0)) // Select everything.
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func closeNamePrompt() {
	namePrompt.accept = nil
	setWindowText(promptHWND, "")
	layoutControls(mainHWND)
	pSetFocus.Call(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func acceptNamePrompt() {
	accept, value := namePrompt.accept, strings.TrimSpace(getWindowText(promptHWND))
	if accept == nil {
		return
	}
	if err := accept(value); err != nil {
		setActionResult(err, "")
		return
	}
	closeNamePrompt()
}

func layoutNamePrompt(w int) {
	if promptHWND == 0 {
		return
	}
	if namePrompt.accept == nil {
		pShowWindowCtl.Call(promptHWND, swHide)
		return
	}
	pSetWindowPos.Call(promptHWND, 0, uintptr(w/2-186), 262, 372, 32, swpNoZOrder|swpShow)
}

func drawNamePrompt(hdc uintptr, w, h int) {
	if namePrompt.accept == nil {
		return
	}
	c := int32(w / 2)
	r := rect{c - 210, 200, c + 210, 370}
	namePrompt.panel = r
	namePrompt.cancel, namePrompt.save = rect{c + 10, 314, c + 96, 352}, rect{c + 104, 314, c + 186, 352}
	roundFill(hdc, rect{r.Left + 3, r.Top + 6, r.Right + 3, r.Bottom + 6}, glassMix(cBG, cPanel, 0.3), 24)
	roundFill(hdc, r, cPanel, 24)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.4), 1, 24)
	text(hdc, namePrompt.title, rect{r.Left + 24, r.Top + 14, r.Right - 24, r.Top + 50}, fontCard, cText, dtLeft|dtVCenter|dtSingleLine)
	drawButton(hdc, namePrompt.cancel, "Cancelar", false)
	drawButton(hdc, namePrompt.save, nonEmpty(namePrompt.button, "Guardar"), true)
}

// While open, the prompt owns the clicks.
func handleNamePromptClick(x, y int) bool {
	if namePrompt.accept == nil {
		return false
	}
	if inRect(x, y, namePrompt.save) {
		acceptNamePrompt()
	} else if inRect(x, y, namePrompt.cancel) || !inRect(x, y, namePrompt.panel) {
		closeNamePrompt()
	}
	return true
}

func keyDown(key uintptr) bool {
	state, _, _ := user32.NewProc("GetKeyState").Call(key)
	return state&0x8000 != 0
}

func messageKey(m *msg) (key uintptr, repeated bool) { return m.WParam, m.LParam&(1<<30) != 0 }
