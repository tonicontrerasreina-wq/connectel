//go:build windows

package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// The administrator's page. Everything here belongs to the window's thread;
// the answers of the server return to it through adminResults.

type adminUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	App   string `json:"app"`
	Total int    `json:"total"`
	First int64  `json:"first"`
	Seen  int64  `json:"seen"`
}

func (u adminUser) label() string { return nonEmpty(u.Name, "Sin Telegram") }

// adminGame is one title, whatever the platforms it is on.
type adminGame struct {
	key, name string
	sources   []string
	users     int
}

// platforms are those of the game in the order of the tabs.
func (g adminGame) platforms() []string {
	list := slices.Clone(g.sources)
	slices.SortFunc(list, func(a, b string) int { return slices.Index(vaultSources[:], a) - slices.Index(vaultSources[:], b) })
	return list
}

func (g adminGame) folder() gameFolder { return gameFolder{Name: g.name, Source: g.sources[0]} }

type adminForm struct {
	game        adminGame
	folder      gameFolder
	name, about string // Last text written by the program, to respect what is typed.
	cover       string
	photos      []string
	ownPhotos   bool
}

type adminList struct {
	area        rect
	scroll, max int
}

type adminPanelState struct {
	open     bool
	key      ed25519.PrivateKey
	tab      string
	scope    string // adminScopeAll, or the identifier of a user.
	docs     map[string]adminPolicy
	users    []adminUser
	now      int64
	catalog  []adminGame // Those of everybody together.
	platform string      // The one shown of the catalog; empty for all.
	selected string
	games    []adminGame // Those of the selected user.
	source   string
	query    string
	form     *adminForm
	screens  screenEdit
	busy     string
	problem  string
	left     adminList
	right    adminList
	session  int
}

var (
	adminPanel = adminPanelState{}

	adminSearchHWND, adminNameHWND, adminAboutHWND, adminMessageHWND, adminShelfHWND uintptr

	adminResults struct {
		sync.Mutex
		list []func()
	}
	adminBoxes    []rect // Drawn behind the text boxes.
	adminFailures int
	adminLocked   time.Time
)

const (
	adminTop       = 132
	adminOnlineFor = int64(7 * time.Minute / time.Millisecond)
	adminAboutMax  = 4000
)

var adminTabNames = []struct{ key, label string }{{"users", "Usuarios"}, {"games", "Juegos"}, {"screens", "Pantallas"}}

// ---- Opening and work in the background --------------------------------------

func askAdminPassword() {
	if !hasAdminKey() || adminPanel.open || namePrompt.accept != nil {
		return
	}
	askText("Contraseña de administrador", "", "Entrar", true, 128, func(password string) error {
		if wait := time.Until(adminLocked); wait > 0 {
			return fmt.Errorf("Demasiados intentos. Espera %d segundos.", int(wait.Seconds())+1)
		}
		key, err := openAdminKey(adminKeyPath(), password)
		if err != nil {
			if errors.Is(err, errAdminPassword) {
				if adminFailures++; adminFailures >= 5 {
					adminFailures, adminLocked = 0, time.Now().Add(time.Minute)
				}
			}
			return err
		}
		adminFailures = 0
		openAdminPanel(key)
		return nil
	})
}

func openAdminPanel(key ed25519.PrivateKey) {
	leavePages()
	adminPanel = adminPanelState{open: true, key: key, tab: "users", scope: adminScopeAll, docs: map[string]adminPolicy{}, session: adminPanel.session + 1}
	if adminServerURL == "" {
		adminPanel.problem = "El servidor todavía no está puesto en marcha."
		return
	}
	loadAdminData()
	session := adminPanel.session
	go func() { // Who is connected changes by itself.
		for {
			select {
			case <-uiStop:
				return
			case <-time.After(30 * time.Second):
			}
			closed := make(chan bool, 1)
			onWindow(func() {
				closed <- !adminPanel.open || adminPanel.session != session
				if adminPanel.open && adminPanel.session == session && adminPanel.tab == "users" && adminPanel.busy == "" {
					loadAdminUsers()
				}
			})
			select {
			case stop := <-closed:
				if stop {
					return
				}
			case <-uiStop:
				return
			}
		}
	}()
}

func closeAdminPanel() {
	adminPanel = adminPanelState{session: adminPanel.session} // The key leaves the memory in use.
	layoutControls(mainHWND)
	pSetFocus.Call(mainHWND)
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func onWindow(do func()) {
	adminResults.Lock()
	adminResults.list = append(adminResults.list, do)
	adminResults.Unlock()
	pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
}

func runAdminResults() {
	adminResults.Lock()
	list := adminResults.list
	adminResults.list = nil
	adminResults.Unlock()
	for _, do := range list {
		do()
	}
}

// adminWork runs outside the window's thread; its answer returns to it.
func adminWork(busy string, work func() (func(), error)) {
	session := adminPanel.session
	if busy != "" {
		adminPanel.busy = busy
	}
	go func() {
		done, err := work()
		onWindow(func() {
			if !adminPanel.open || adminPanel.session != session {
				return
			}
			if busy != "" {
				adminPanel.busy = ""
			}
			if err != nil {
				setActionResult(err, "")
				return
			}
			done()
		})
	}()
}

func readPolicy(doc *signedPolicy, scope string) (adminPolicy, error) {
	p := adminPolicy{Scope: scope}
	if doc != nil {
		var err error
		if p, err = openPolicy(*doc, scope); err != nil {
			return p, fmt.Errorf("Los cambios guardados en el servidor no son válidos: %w", err)
		}
	}
	if p.Games == nil {
		p.Games = map[string]gameEdit{}
	}
	return p, nil
}

func loadAdminUsers() {
	key := adminPanel.key
	adminWork("", func() (func(), error) {
		var answer struct {
			Now   int64       `json:"now"`
			Users []adminUser `json:"users"`
		}
		err := adminOrder(key, "users", nil, &answer)
		return func() { adminPanel.users, adminPanel.now, adminPanel.problem = answer.Users, answer.Now, "" }, err
	})
}

func loadAdminData() {
	loadAdminUsers()
	key := adminPanel.key
	ns.RLock()
	own := ns.Folders
	ns.RUnlock()
	adminWork("Cargando…", func() (func(), error) {
		var answer struct {
			Doc   *signedPolicy `json:"doc"`
			Games []struct {
				Name   string `json:"name"`
				Source string `json:"source"`
				Users  int    `json:"users"`
			} `json:"games"`
		}
		if err := adminOrder(key, "catalog", nil, &answer); err != nil {
			return nil, err
		}
		doc, err := readPolicy(answer.Doc, adminScopeAll)
		if err != nil {
			return nil, err
		}
		list := newAdminCatalog()
		for _, g := range answer.Games {
			list.add(g.Name, g.Source, g.Users)
		}
		for _, g := range own {
			if g.Source != localSource {
				list.add(g.Name, g.Source, 0)
			}
		}
		for gameKey, edit := range doc.Games {
			if _, ok := list.at[gameKey]; !ok && edit.Original != "" {
				list.add(edit.Original, "telegram", 0)
			}
		}
		games := list.sorted()
		return func() {
			adminPanel.catalog, adminPanel.docs[adminScopeAll] = games, doc
			if adminPanel.scope == adminScopeAll {
				showAdminScreens()
			}
		}, nil
	})
}

type adminCatalog struct {
	at   map[string]int
	list []adminGame
}

func newAdminCatalog() *adminCatalog { return &adminCatalog{at: map[string]int{}} }

func (c *adminCatalog) add(name, source string, users int) {
	key := gameGroupingKey(gameFolder{Name: name, Source: source})
	if key == "" {
		return
	}
	i, ok := c.at[key]
	if !ok {
		i = len(c.list)
		c.at[key] = i
		c.list = append(c.list, adminGame{key: key, name: cleanGameTitle(name)})
	}
	g := &c.list[i]
	g.users = max(g.users, users)
	if !slices.Contains(g.sources, source) {
		g.sources = append(g.sources, source)
	}
}

func (c *adminCatalog) sorted() []adminGame {
	slices.SortFunc(c.list, func(a, b adminGame) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	return c.list
}

func selectAdminUser(id string) {
	if adminPanel.busy != "" {
		return
	}
	adminPanel.selected, adminPanel.games, adminPanel.source = id, nil, ""
	adminPanel.right.scroll = 0
	key := adminPanel.key
	ns.RLock()
	own := ns.Folders
	ns.RUnlock()
	adminWork("Cargando…", func() (func(), error) {
		var answer struct {
			Games [][2]string   `json:"games"`
			Doc   *signedPolicy `json:"doc"`
		}
		if err := adminOrder(key, "user", map[string]any{"id": id}, &answer); err != nil {
			return nil, err
		}
		doc, err := readPolicy(answer.Doc, id)
		if err != nil {
			return nil, err
		}
		list := newAdminCatalog()
		for _, g := range answer.Games {
			list.add(g[0], g[1], 0)
		}
		// The Telegram chat is the same for everybody, so it is taken from here.
		for _, g := range own {
			if g.Source == "telegram" {
				list.add(g.Name, g.Source, 0)
			}
		}
		games := list.sorted()
		return func() {
			if adminPanel.docs[id] = doc; adminPanel.selected == id {
				adminPanel.games = games
				adminPanel.source = firstAdminSource(games)
			}
		}, nil
	})
}

func firstAdminSource(games []adminGame) string {
	for _, source := range vaultSources {
		if source != "telegram" && slices.ContainsFunc(games, func(g adminGame) bool { return slices.Contains(g.sources, source) }) {
			return source
		}
	}
	return "telegram"
}

// changeAdminPolicy publishes a new version for everybody or for one person.
func changeAdminPolicy(scope, message string, change func(*adminPolicy), done func()) {
	current, ok := adminPanel.docs[scope]
	if !ok || adminPanel.busy != "" {
		setActionResult(errors.New("Espera a que termine lo anterior."), "")
		return
	}
	var next adminPolicy
	raw, _ := json.Marshal(current)
	_ = json.Unmarshal(raw, &next)
	if next.Games == nil {
		next.Games = map[string]gameEdit{}
	}
	change(&next)
	for key, edit := range next.Games {
		if edit.empty() {
			delete(next.Games, key)
		}
	}
	next.Scope, next.Version = scope, current.Version+1
	key := adminPanel.key
	adminWork("Publicando…", func() (func(), error) {
		doc, err := publishPolicy(key, next)
		if err != nil {
			return nil, err
		}
		who, _ := readAdminIdentity()
		all, mine := &doc, (*signedPolicy)(nil)
		if scope != adminScopeAll {
			all, mine = nil, &doc
		}
		if applyPolicies(all, mine, who.ID) {
			saveAdminChanges()
		}
		return func() {
			adminPanel.docs[scope] = next
			setActionResult(nil, message)
			if done != nil {
				done()
			}
		}, nil
	})
}

// ---- What is shown -------------------------------------------------------------

func adminScopeName() string {
	for _, u := range adminPanel.users {
		if u.ID == adminPanel.scope {
			return u.label()
		}
	}
	return "este usuario"
}

func adminScopeEnd() string {
	if adminPanel.scope == adminScopeAll {
		return "a todos"
	}
	return "a " + adminScopeName()
}

func setAdminScope(scope, tab string) {
	adminPanel.scope, adminPanel.tab, adminPanel.form = scope, tab, nil
	adminPanel.left.scroll, adminPanel.right.scroll = 0, 0
	adminPanel.query, adminPanel.platform = "", ""
	setWindowText(adminSearchHWND, "")
	showAdminScreens()
}

// showAdminScreens fills the form of the screens with what is published.
func showAdminScreens() {
	s := adminPanel.docs[adminPanel.scope].Screens
	s.HideTabs = slices.Clone(s.HideTabs)
	adminPanel.screens = s
	setWindowText(adminMessageHWND, s.Message)
	setWindowText(adminShelfHWND, s.ShelfTitle)
}

func adminMatches(games []adminGame, source string) []adminGame {
	q := strings.ToLower(strings.TrimSpace(adminPanel.query))
	out := make([]adminGame, 0, len(games))
	for _, g := range games {
		if source != "" && !slices.Contains(g.sources, source) {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(g.name+" "+adminPanel.docs[adminPanel.scope].Games[g.key].Name), q) {
			out = append(out, g)
		}
	}
	return out
}

func seenLabel(now, seen int64) string {
	ago := time.Duration(now-seen) * time.Millisecond
	switch {
	case now-seen <= adminOnlineFor:
		return "Conectado ahora"
	case ago < time.Hour:
		return fmt.Sprintf("Hace %d min", int(ago.Minutes()))
	case ago < 24*time.Hour:
		return fmt.Sprintf("Hace %d h", int(ago.Hours()))
	case ago < 48*time.Hour:
		return "Ayer"
	}
	return fmt.Sprintf("Hace %d días", int(ago.Hours()/24))
}

func countLabel(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func adminSummary() string {
	online, hidden, edited := 0, 0, 0
	for _, u := range adminPanel.users {
		online += b2i(adminPanel.now-u.Seen <= adminOnlineFor)
	}
	for _, e := range adminPanel.docs[adminScopeAll].Games {
		hidden += b2i(e.Hidden)
		e.Hidden = false
		edited += b2i(!e.empty())
	}
	return strings.Join([]string{countLabel(len(adminPanel.users), "usuario", "usuarios"), countLabel(online, "conectado ahora", "conectados ahora"),
		countLabel(hidden, "juego eliminado", "juegos eliminados"), countLabel(edited, "juego cambiado", "juegos cambiados")}, "  ·  ")
}

func adminSplit(w int) (left, right rect) {
	bottom := int32(0)
	split := int32(28 + min(480, w*36/100))
	return rect{28, adminTop, split, bottom}, rect{split + 16, adminTop, int32(w - 28), bottom}
}

func adminScreensPanel(w int) rect {
	width := min(860, w-56)
	return rect{int32((w - width) / 2), adminTop, int32((w + width) / 2), 0}
}

// layoutAdmin places the text boxes. It returns true while the page is open.
func layoutAdmin(w, h int) bool {
	if adminSearchHWND == 0 {
		return false
	}
	place := map[uintptr]rect{}
	adminBoxes = adminBoxes[:0]
	if adminPanel.open && namePrompt.accept == nil && adminPanel.problem == "" {
		left, right := adminSplit(w)
		switch {
		case adminPanel.tab == "users" && adminPanel.selected != "":
			place[adminSearchHWND] = rect{right.Left + 20, adminTop + 138, right.Right - 20, adminTop + 168}
		case adminPanel.tab == "games":
			place[adminSearchHWND] = rect{left.Left + 16, adminTop + 16, left.Right - 16, adminTop + 46}
			if adminPanel.form != nil {
				place[adminNameHWND] = rect{right.Left + 20, adminTop + 84, right.Right - 20, adminTop + 114}
				place[adminAboutHWND] = rect{right.Left + 20, adminTop + 150, right.Right - 20, adminTop + 246}
			}
		case adminPanel.tab == "screens":
			p := adminScreensPanel(w)
			place[adminMessageHWND] = rect{p.Left + 24, adminTop + 78, p.Right - 24, adminTop + 108}
			place[adminShelfHWND] = rect{p.Left + 24, adminTop + 152, p.Right - 24, adminTop + 182}
		}
	}
	for _, edit := range []uintptr{adminSearchHWND, adminNameHWND, adminAboutHWND, adminMessageHWND, adminShelfHWND} {
		if r, ok := place[edit]; ok {
			adminBoxes = append(adminBoxes, r)
			inset := int32(12)
			if edit == adminSearchHWND {
				inset = 36
			}
			r = rect{r.Left + inset, r.Top + 6, r.Right - 6, r.Bottom - 5}
			pSetWindowPos.Call(edit, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoZOrder|swpShow)
		} else {
			pShowWindowCtl.Call(edit, swHide)
		}
	}
	if !adminPanel.open {
		return false
	}
	for _, edit := range []uintptr{searchHWND, brandNameHWND, brandLogoHWND, apiIDHWND, apiHashHWND, passwordHWND, phoneHWND, phoneCodeHWND, epicCodeHWND, sourceChatHWND, sourceTopicHWND} {
		pShowWindowCtl.Call(edit, swHide)
	}
	return true
}

func drawAdminHit(hdc uintptr, r rect, label, key, value string, accent bool) {
	drawButton(hdc, r, label, accent)
	actionHits = append(actionHits, hitRect{R: r, Key: key, Text: value})
}

// drawAdminRows paints only the rows in sight and cuts their hits.
func drawAdminRows(hdc uintptr, list *adminList, area rect, height, count int, paint func(i int, r rect)) {
	list.area = area
	view := int(area.Bottom - area.Top)
	list.max = max(0, count*height-view)
	list.scroll = max(0, min(list.max, list.scroll))
	before := len(actionHits)
	drawScrollableLayer(hdc, area, func() {
		for i := list.scroll / height; i < count; i++ {
			top := area.Top + int32(i*height-list.scroll)
			if top >= area.Bottom {
				break
			}
			paint(i, rect{area.Left, top, area.Right - 10, top + int32(height) - 4})
		}
	})
	kept := actionHits[:before]
	for _, hit := range actionHits[before:] {
		if hit.R = visibleCardRect(hit.R, int(area.Top), int(area.Bottom)); hit.R.Bottom > hit.R.Top {
			kept = append(kept, hit)
		}
	}
	actionHits = kept
	if list.max > 0 {
		length := max(28, view*view/(view+list.max))
		at := area.Top + int32((view-length)*list.scroll/list.max)
		roundFill(hdc, rect{area.Right - 5, at, area.Right - 1, at + int32(length)}, cLine, 4)
	}
}

func scrollAdmin(delta int) {
	for _, list := range []*adminList{&adminPanel.left, &adminPanel.right} {
		if inRect(int(glassMouse.X), int(glassMouse.Y), list.area) {
			list.scroll = max(0, min(list.max, list.scroll-delta*96/120))
			pInvalidateRect.Call(mainHWND, 0, 0)
		}
	}
}

func drawAdminPanel(hdc uintptr, w, h int) {
	adminPanel.left.area, adminPanel.right.area = rect{}, rect{}
	drawAdminHit(hdc, rect{28, 20, 124, 58}, "← Salir", "admin_close", "", false)
	text(hdc, "Panel de administrador", rect{142, 20, int32(w - 300), 58}, fontTitle, cText, dtSingleLine|dtVCenter)
	if adminPanel.problem != "" {
		text(hdc, adminPanel.problem, rect{28, adminTop, int32(w - 28), int32(h - 60)}, fontCard, cMuted, dtCenter|dtVCenter|dtSingleLine)
		return
	}
	drawAdminHit(hdc, rect{int32(w - 148), 20, int32(w - 28), 58}, "Actualizar", "admin_reload", "", false)
	x := int32(28)
	for _, tab := range adminTabNames {
		r := rect{x, 74, x + 116, 112}
		active := adminPanel.tab == tab.key
		if active {
			roundFill(hdc, r, glassMix(cPanel2, cAccent, 0.4), 18)
		}
		color := cMuted
		if active || inRect(int(glassMouse.X), int(glassMouse.Y), r) {
			color = cText
		}
		text(hdc, tab.label, r, fontBody, color, dtCenter|dtVCenter|dtSingleLine)
		actionHits = append(actionHits, hitRect{R: r, Key: "admin_tab", Text: tab.key})
		x += 124
	}
	if adminPanel.scope != adminScopeAll {
		label := "Solo para " + adminScopeName() + "   ×"
		r := rect{x + 12, 76, min32(int32(w-200), x+44+int32(textWidth(hdc, label, fontBody))), 110}
		drawAdminHit(hdc, r, label, "admin_everybody", "", false)
		x = r.Right
	}
	status := nonEmpty(adminPanel.busy, adminSummary())
	text(hdc, status, rect{x + 16, 74, int32(w - 30), 112}, fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine|dtEndEllipsis)
	switch adminPanel.tab {
	case "users":
		drawAdminUsers(hdc, w, h)
	case "games":
		drawAdminGames(hdc, w, h)
	case "screens":
		drawAdminScreens(hdc, w, h)
	}
	for _, r := range adminBoxes {
		roundFill(hdc, r, cPanel2, 12)
		strokeRound(hdc, r, cLine, 1, 12)
	}
	if len(adminBoxes) > 0 && adminPanel.tab != "screens" {
		r := adminBoxes[0] // The search is always the first.
		drawIcon(hdc, rect{r.Left + 9, r.Top, r.Left + 31, r.Bottom}, "search", 16, cMuted)
	}
}

func drawAdminUsers(hdc uintptr, w, h int) {
	left, right := adminSplit(w)
	left.Bottom, right.Bottom = int32(h-20), int32(h-20)
	drawGlassPanel(hdc, left, 22, 0)
	drawGlassPanel(hdc, right, 22, 0)
	if len(adminPanel.users) == 0 {
		text(hdc, "Todavía no hay nadie. Aparecerán cuando se actualicen y cierren el aviso.", rect{left.Left + 24, left.Top + 24, left.Right - 24, left.Bottom - 24}, fontBody, cMuted, dtWordBreak)
	}
	drawAdminRows(hdc, &adminPanel.left, rect{left.Left + 10, left.Top + 12, left.Right - 6, left.Bottom - 12}, 62, len(adminPanel.users), func(i int, r rect) {
		u := adminPanel.users[i]
		if adminPanel.selected == u.ID {
			roundFill(hdc, r, cPanel2, 14)
		} else if inRect(int(glassMouse.X), int(glassMouse.Y), r) {
			roundFill(hdc, r, glassMix(cPanel, cPanel2, 0.6), 14)
		}
		online := adminPanel.now-u.Seen <= adminOnlineFor
		dot := cMuted
		if online {
			dot = rgb(70, 201, 126)
		}
		roundFill(hdc, rect{r.Left + 14, r.Top + 24, r.Left + 24, r.Top + 34}, dot, 10)
		text(hdc, u.label(), rect{r.Left + 38, r.Top + 6, r.Right - 90, r.Top + 32}, fontCardSmall, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
		text(hdc, seenLabel(adminPanel.now, u.Seen)+"  ·  v"+u.App, rect{r.Left + 38, r.Top + 31, r.Right - 90, r.Top + 52}, fontSmall, cMuted, dtSingleLine|dtVCenter|dtEndEllipsis)
		text(hdc, countLabel(u.Total, "juego", "juegos"), rect{r.Right - 88, r.Top, r.Right - 12, r.Bottom}, fontSmall, cMuted, dtRight|dtVCenter|dtSingleLine)
		actionHits = append(actionHits, hitRect{R: r, Key: "admin_user", Text: u.ID})
	})
	at := slices.IndexFunc(adminPanel.users, func(u adminUser) bool { return u.ID == adminPanel.selected })
	if at < 0 {
		text(hdc, "Elige un usuario para ver sus juegos.", right, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
		return
	}
	u := adminPanel.users[at]
	x := right.Left + 20
	text(hdc, u.label(), rect{x, right.Top + 14, right.Right - 400, right.Top + 46}, fontCard, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
	text(hdc, seenLabel(adminPanel.now, u.Seen)+"  ·  desde el "+time.UnixMilli(u.First).Format("02/01/2006"), rect{x, right.Top + 46, right.Right - 400, right.Top + 68}, fontSmall, cMuted, dtSingleLine|dtVCenter|dtEndEllipsis)
	drawAdminHit(hdc, rect{right.Right - 390, right.Top + 18, right.Right - 214, right.Top + 56}, "Cambiar sus pantallas", "admin_user_screens", u.ID, false)
	drawAdminHit(hdc, rect{right.Right - 206, right.Top + 18, right.Right - 20, right.Top + 56}, "Borrar sus datos", "admin_forget", u.ID, false)
	chip := x
	for _, source := range vaultSources {
		n := 0
		for _, g := range adminPanel.games {
			n += b2i(slices.Contains(g.sources, source))
		}
		if n == 0 {
			continue
		}
		label := fmt.Sprintf("%s  %d", shortProvider(source), n)
		r := rect{chip, right.Top + 86, chip + 46 + int32(textWidth(hdc, label, fontSmall)), right.Top + 122}
		if r.Right > right.Right-10 {
			break
		}
		if adminPanel.source == source {
			roundFill(hdc, r, glassMix(cPanel2, cAccent, 0.4), 18)
		} else {
			roundFill(hdc, r, cPanel2, 18)
		}
		drawProviderIcon(hdc, rect{r.Left + 10, r.Top + 9, r.Left + 28, r.Top + 27}, source)
		text(hdc, label, rect{r.Left + 34, r.Top, r.Right, r.Bottom}, fontSmall, cText, dtLeft|dtVCenter|dtSingleLine)
		actionHits = append(actionHits, hitRect{R: r, Key: "admin_source", Text: source})
		chip = r.Right + 8
	}
	games := adminMatches(adminPanel.games, adminPanel.source)
	mine, all := adminPanel.docs[u.ID].Games, adminPanel.docs[adminScopeAll].Games
	drawAdminRows(hdc, &adminPanel.right, rect{right.Left + 10, right.Top + 182, right.Right - 6, right.Bottom - 12}, 50, len(games), func(i int, r rect) {
		g := games[i]
		edit := mine[g.key]
		color, note := cText, ""
		switch {
		case all[g.key].Hidden:
			color, note = cMuted, "Eliminado para todos"
		case edit.Hidden:
			color, note = cMuted, "Eliminado para "+u.label()
		}
		drawAdminGameRow(hdc, r, g, []string{adminPanel.source}, nonEmpty(edit.Name, all[g.key].Name), note, color, 226)
		drawAdminHit(hdc, rect{r.Right - 216, r.Top + 6, r.Right - 122, r.Bottom - 6}, "Cambiar", "admin_edit_user", g.key, false)
		if !all[g.key].Hidden {
			drawAdminHit(hdc, rect{r.Right - 114, r.Top + 6, r.Right - 8, r.Bottom - 6}, hideLabel(edit.Hidden), "admin_hide_user", g.key, false)
		}
	})
}

func shortProvider(source string) string {
	return map[string]string{"epic": "Epic", "ubisoft": "Ubisoft", "ea": "EA", "microsoft": "Microsoft", "minecraft": "Minecraft"}[source] + map[string]string{"telegram": "Telegram", "steam": "Steam"}[source]
}

func max32(a, b int32) int32 { return -min32(-a, -b) }

func hideLabel(hidden bool) string {
	if hidden {
		return "Devolver"
	}
	return "Eliminar"
}

// drawAdminGameRow shows first the platform being looked at; the others that
// are given go at the end of the row.
func drawAdminGameRow(hdc uintptr, r rect, g adminGame, platforms []string, renamed, note string, color uintptr, reserved int32) {
	drawProviderIcon(hdc, rect{r.Left + 12, r.Top + 13, r.Left + 32, r.Top + 33}, platforms[0])
	for i := len(platforms) - 1; i > 0; i-- {
		end := r.Right - reserved
		drawProviderIcon(hdc, rect{end - 18, r.Top + 14, end, r.Top + 32}, platforms[i])
		reserved += 26
	}
	name := g.name
	if renamed != "" {
		name = renamed
		note = strings.TrimPrefix(note+"  ·  Antes: "+g.name, "  ·  ")
	}
	box := rect{r.Left + 44, r.Top, r.Right - reserved, r.Bottom}
	if note != "" {
		text(hdc, note, rect{box.Left, r.Top + 24, box.Right, r.Bottom - 2}, fontSmall, cMuted, dtSingleLine|dtVCenter|dtEndEllipsis)
		box.Bottom = r.Top + 26
	}
	text(hdc, name, box, fontBody, color, dtSingleLine|dtVCenter|dtEndEllipsis)
}

// drawAdminPlatforms chooses which platform of the general list is shown.
func drawAdminPlatforms(hdc uintptr, panel rect, shown int) {
	x, y := panel.Left+16, panel.Top+56
	size := min32(46, (panel.Right-panel.Left-32-62)/int32(len(vaultSources))-6)
	chip := func(source string, width int32) rect {
		r := rect{x, y, x + width, y + 32}
		color := cPanel2
		if adminPanel.platform == source {
			color = glassMix(cPanel2, cAccent, 0.4)
		} else if inRect(int(glassMouse.X), int(glassMouse.Y), r) {
			color = glassMix(cPanel2, cAccent, 0.15)
		}
		roundFill(hdc, r, color, 16)
		actionHits = append(actionHits, hitRect{R: r, Key: "admin_platform", Text: source})
		x = r.Right + 6
		return r
	}
	text(hdc, "Todas", chip("", 62), fontSmall, cText, dtCenter|dtVCenter|dtSingleLine)
	for _, source := range vaultSources {
		if slices.ContainsFunc(adminPanel.catalog, func(g adminGame) bool { return slices.Contains(g.sources, source) }) {
			r := chip(source, size)
			middle := (r.Left + r.Right) / 2
			drawProviderIcon(hdc, rect{middle - 9, r.Top + 7, middle + 9, r.Top + 25}, source)
		}
	}
	title := "Todas las plataformas"
	if adminPanel.platform != "" {
		title = shortProvider(adminPanel.platform)
	}
	text(hdc, title+"  ·  "+countLabel(shown, "juego", "juegos")+" entre todos", rect{panel.Left + 22, y + 36, panel.Right - 16, y + 62}, fontSmall, cMuted, dtSingleLine|dtVCenter|dtEndEllipsis)
}

func drawAdminGames(hdc uintptr, w, h int) {
	left, right := adminSplit(w)
	left.Bottom, right.Bottom = int32(h-20), int32(h-20)
	drawGlassPanel(hdc, left, 22, 0)
	drawGlassPanel(hdc, right, 22, 0)
	games, edits := adminMatches(adminPanel.catalog, adminPanel.platform), adminPanel.docs[adminPanel.scope].Games
	drawAdminPlatforms(hdc, left, len(games))
	drawAdminRows(hdc, &adminPanel.left, rect{left.Left + 10, left.Top + 122, left.Right - 6, left.Bottom - 12}, 50, len(games), func(i int, r rect) {
		g := games[i]
		if adminPanel.form != nil && adminPanel.form.game.key == g.key {
			roundFill(hdc, r, cPanel2, 14)
		} else if inRect(int(glassMouse.X), int(glassMouse.Y), r) {
			roundFill(hdc, r, glassMix(cPanel, cPanel2, 0.6), 14)
		}
		edit, color, note := edits[g.key], cText, ""
		if edit.Hidden {
			color, note = cMuted, "Eliminado"
		} else if !edit.empty() && edit.Name == "" {
			note = "Cambiado"
		}
		platforms := g.platforms()
		if adminPanel.platform != "" {
			platforms = []string{adminPanel.platform}
		}
		drawAdminGameRow(hdc, r, g, platforms, edit.Name, note, color, 12)
		actionHits = append(actionHits, hitRect{R: r, Key: "admin_edit", Text: g.key})
	})
	f := adminPanel.form
	if f == nil {
		text(hdc, "Elige un juego para cambiar su nombre, su descripción o sus fotos.", right, fontBody, cMuted, dtCenter|dtVCenter|dtSingleLine)
		return
	}
	refreshAdminForm()
	x, end := right.Left+20, right.Right-20
	edit := edits[f.game.key]
	text(hdc, f.game.name, rect{x, right.Top + 14, end, right.Top + 48}, fontCard, cText, dtSingleLine|dtVCenter|dtEndEllipsis)
	text(hdc, "Nombre", rect{x, right.Top + 56, end, right.Top + 80}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	text(hdc, "Descripción", rect{x, right.Top + 122, end, right.Top + 146}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	y := right.Top + 260
	footer := right.Bottom - 58
	text(hdc, "Portada", rect{x, y, x + 200, y + 22}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	coverH := min32(124, footer-y-150)
	cover := rect{x, y + 26, x + coverH*16/9, y + 26 + coverH}
	roundFill(hdc, cover, cPanel2, 12)
	if target := adminFormCover(); target == "" || !drawArtwork(hdc, cover, target, true) {
		text(hdc, "Sin portada", cover, fontSmall, cMuted, dtCenter|dtVCenter|dtSingleLine)
	}
	bx := cover.Right + 16
	drawAdminHit(hdc, rect{bx, cover.Top, bx + 170, cover.Top + 34}, "Elegir imagen…", "admin_cover_file", "", false)
	drawAdminHit(hdc, rect{bx, cover.Top + 42, bx + 170, cover.Top + 76}, "Pegar un enlace…", "admin_cover_link", "", false)
	if f.cover != "" {
		drawAdminHit(hdc, rect{bx + 178, cover.Top, bx + 348, cover.Top + 34}, "Volver a la original", "admin_cover_reset", "", false)
	}
	y = max32(cover.Bottom, cover.Top+76) + 12
	photos := adminFormPhotos()
	text(hdc, "Fotos", rect{x, y, x + 60, y + 30}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	drawAdminHit(hdc, rect{x + 60, y, x + 190, y + 30}, "Añadir foto…", "admin_photo_file", "", false)
	drawAdminHit(hdc, rect{x + 198, y, x + 348, y + 30}, "Añadir enlace…", "admin_photo_link", "", false)
	if f.ownPhotos {
		drawAdminHit(hdc, rect{x + 356, y, x + 506, y + 30}, "Las originales", "admin_photo_reset", "", false)
	}
	y += 38
	if thumbH := min32(72, footer-y-8); thumbH > 24 {
		thumbW := thumbH * 16 / 9
		for i, photo := range photos {
			r := rect{x + int32(i)*(thumbW+10), y, x + int32(i)*(thumbW+10) + thumbW, y + thumbH}
			if r.Right > end {
				break
			}
			roundFill(hdc, r, cPanel2, 10)
			drawArtwork(hdc, r, photo, true)
			remove := rect{r.Right - 24, r.Top + 4, r.Right - 4, r.Top + 24}
			roundFill(hdc, remove, cPanel, 20)
			text(hdc, "×", remove, fontBody, cText, dtCenter|dtVCenter|dtSingleLine)
			actionHits = append(actionHits, hitRect{R: remove, Key: "admin_photo_remove", ID: int64(i)})
		}
	}
	by := right.Bottom - 52
	drawAdminHit(hdc, rect{x, by, x + 130, by + 38}, hideLabel(edit.Hidden), "admin_hide", f.game.key, false)
	if !edit.empty() {
		drawAdminHit(hdc, rect{x + 138, by, x + 308, by + 38}, "Dejarlo como antes", "admin_restore", f.game.key, false)
	}
	drawAdminHit(hdc, rect{end - 180, by, end, by + 38}, "Guardar cambios", "admin_save", "", true)
}

func drawAdminScreens(hdc uintptr, w, h int) {
	p := adminScreensPanel(w)
	p.Bottom = int32(min(h-20, adminTop+500))
	drawGlassPanel(hdc, p, 22, 0)
	x, end := p.Left+24, p.Right-24
	text(hdc, "Lo que se ve en Connectel", rect{x, p.Top + 12, end, p.Top + 46}, fontCard, cText, dtSingleLine|dtVCenter)
	text(hdc, "Mensaje arriba de la biblioteca (vacío = ninguno)", rect{x, p.Top + 50, end, p.Top + 74}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	text(hdc, "Título de Descubrir (vacío = el de siempre)", rect{x, p.Top + 124, end, p.Top + 148}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	toggle := func(r rect, label string, shown bool, key, value string) {
		mark := "Oculto  ·  "
		if shown {
			mark = "✓ Se ve  ·  "
		}
		drawAdminHit(hdc, r, mark+label, key, value, false)
	}
	y := p.Top + 200
	text(hdc, "Pulsa cada apartado para mostrarlo u ocultarlo", rect{x, y, end, y + 24}, fontSmall, cMuted, dtSingleLine|dtVCenter)
	y += 32
	column := (end - x - 16) / 3
	entries := append([]string{"shelf"}, vaultSources[:]...)
	for i, source := range entries {
		cx, cy := x+int32(i%3)*(column+8), y+int32(i/3)*46
		r := rect{cx, cy, cx + column, cy + 38}
		if source == "shelf" {
			toggle(r, "Descubrir", !adminPanel.screens.HideShelf, "admin_shelf", "")
		} else {
			toggle(r, shortProvider(source), !slices.Contains(adminPanel.screens.HideTabs, source), "admin_hide_tab", source)
		}
	}
	by := p.Bottom - 56
	text(hdc, "Los cambios se aplican "+adminScopeEnd()+".", rect{x, by, end - 200, by + 38}, fontSmall, cMuted, dtSingleLine|dtVCenter|dtEndEllipsis)
	drawAdminHit(hdc, rect{end - 180, by, end, by + 38}, "Guardar cambios", "admin_save_screens", "", true)
}

// ---- Form of a game --------------------------------------------------------------

func readEdit(hwnd uintptr) string {
	buf := make([]uint16, adminAboutMax+64)
	n, _, _ := pGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return strings.TrimSpace(strings.ReplaceAll(syscall.UTF16ToString(buf[:n]), "\r\n", "\n"))
}

func writeEdit(hwnd uintptr, value string) {
	setWindowText(hwnd, strings.ReplaceAll(value, "\n", "\r\n"))
}

// adminOriginal is the game before the changes of the current scope.
func adminOriginal(f *adminForm) (name, about, cover string, photos []string) {
	m, _ := originalGameMetadata(f.folder)
	name, cover, photos = originalDisplayName(f.folder), originalGameCover(f.folder), m.Screenshots
	if m.Description != "" {
		about = spanishDescription(m.Description)
	}
	if adminPanel.scope != adminScopeAll {
		all := adminPanel.docs[adminScopeAll].Games[f.game.key]
		name, about, cover = nonEmpty(all.Name, name), nonEmpty(all.Description, about), nonEmpty(all.Cover, cover)
		if len(all.Photos) > 0 {
			photos = all.Photos
		}
	}
	return name, shortAbout(about), cover, photos
}

func shortAbout(about string) string {
	about = strings.TrimSpace(strings.ReplaceAll(about, "\r\n", "\n"))
	if runes := []rune(about); len(runes) > adminAboutMax/2 {
		about = strings.TrimSpace(string(runes[:adminAboutMax/2]))
	}
	return about
}

func openAdminForm(key string) {
	list := append(slices.Clone(adminPanel.catalog), adminPanel.games...)
	at := slices.IndexFunc(list, func(g adminGame) bool { return g.key == key })
	if at < 0 {
		return
	}
	game := list[at]
	f := &adminForm{game: game, folder: game.folder()}
	ns.RLock()
	for _, g := range ns.Folders { // The real entry finds its pictures better.
		if g.Source != localSource && gameGroupingKey(g) == key {
			f.folder = g
			break
		}
	}
	ns.RUnlock()
	adminPanel.form = f
	edit := adminPanel.docs[adminPanel.scope].Games[key]
	f.cover, f.photos, f.ownPhotos = edit.Cover, slices.Clone(edit.Photos), len(edit.Photos) > 0
	name, about, _, _ := adminOriginal(f)
	f.name, f.about = nonEmpty(edit.Name, name), shortAbout(nonEmpty(edit.Description, about))
	setWindowText(adminNameHWND, f.name)
	writeEdit(adminAboutHWND, f.about)
	requestGameMetadata(f.folder)
}

// refreshAdminForm shows the original texts when they arrive, unless the
// administrator has already written something.
func refreshAdminForm() {
	f := adminPanel.form
	if adminNameHWND == 0 {
		return
	}
	edit := adminPanel.docs[adminPanel.scope].Games[f.game.key]
	name, about, _, _ := adminOriginal(f)
	name, about = nonEmpty(edit.Name, name), shortAbout(nonEmpty(edit.Description, about))
	if name != f.name && readEdit(adminNameHWND) == strings.TrimSpace(f.name) {
		f.name = name
		setWindowText(adminNameHWND, name)
	}
	if about != f.about && readEdit(adminAboutHWND) == f.about {
		f.about = about
		writeEdit(adminAboutHWND, about)
	}
}

func adminFormCover() string {
	_, _, cover, _ := adminOriginal(adminPanel.form)
	return nonEmpty(adminPanel.form.cover, cover)
}

func adminFormPhotos() []string {
	if adminPanel.form.ownPhotos {
		return adminPanel.form.photos
	}
	_, _, _, photos := adminOriginal(adminPanel.form)
	return photos
}

// formEdit keeps only what is different from the original.
func formEdit(f *adminForm, name, about string, previous gameEdit) gameEdit {
	oldName, oldAbout, oldCover, _ := adminOriginal(f)
	edit := gameEdit{Hidden: previous.Hidden, Original: f.game.name}
	if name != "" && name != strings.TrimSpace(oldName) {
		edit.Name = name
	}
	if about != "" && about != oldAbout {
		edit.Description = about
	}
	if f.cover != oldCover {
		edit.Cover = f.cover
	}
	if f.ownPhotos {
		edit.Photos = slices.Clone(f.photos)
	}
	return edit
}

func addAdminPicture(cover, fromFile bool) {
	f := adminPanel.form
	use := func(url string) {
		if adminPanel.form != f {
			return
		}
		if cover {
			f.cover = url
		} else {
			f.photos, f.ownPhotos = append(slices.Clone(adminFormPhotos()), url), true
		}
		setActionResult(nil, "Imagen lista. Pulsa Guardar cambios para publicarla")
	}
	if !fromFile {
		askText("Enlace de la imagen", "", "Usar", false, 1000, func(link string) error {
			if !allowedArtwork(link) {
				return errors.New("Pega un enlace que empiece por https://")
			}
			use(link)
			return nil
		})
		return
	}
	if adminPanel.busy != "" {
		return
	}
	path := pickFile("Elige una imagen", "", "Imágenes\x00*.jpg;*.jpeg;*.png;*.webp\x00")
	if path == "" {
		return
	}
	key := adminPanel.key
	adminWork("Subiendo la imagen…", func() (func(), error) {
		url, err := uploadPicture(key, path)
		return func() { use(url) }, err
	})
}

func confirmAdmin(message string) bool {
	answer, _, _ := pMessageBoxW.Call(mainHWND, uintptr(unsafe.Pointer(utf16(message))), uintptr(unsafe.Pointer(utf16("Panel de administrador"))), 0x134)
	return answer == 6
}

func toggleAdminHidden(scope, key string) {
	name := key
	for _, g := range append(slices.Clone(adminPanel.catalog), adminPanel.games...) {
		if g.key == key {
			name = g.name
			break
		}
	}
	hide := !adminPanel.docs[scope].Games[key].Hidden
	end := "a todos"
	if scope != adminScopeAll {
		end = "a este usuario"
	}
	message := "«" + name + "» vuelve a aparecerle " + end
	if hide {
		message = "«" + name + "» dejará de aparecerle " + end
		if scope == adminScopeAll && !confirmAdmin("¿Eliminar «"+name+"» para todos?\n\nDejará de verse en el Connectel de todo el mundo. No se desinstala de sus ordenadores y podrás devolverlo cuando quieras.") {
			return
		}
	}
	changeAdminPolicy(scope, message, func(p *adminPolicy) {
		edit := p.Games[key]
		edit.Hidden, edit.Original = hide, name
		p.Games[key] = edit
	}, nil)
}

func handleAdminClick(x, y int, dbl bool) {
	if dbl {
		return
	}
	for _, hit := range slices.Clone(actionHits) {
		if inRect(x, y, hit.R) {
			runAdminAction(hit)
			layoutControls(mainHWND)
			pInvalidateRect.Call(mainHWND, 0, 0)
			return
		}
	}
}

func runAdminAction(hit hitRect) {
	a := &adminPanel
	switch hit.Key {
	case "admin_close":
		closeAdminPanel()
	case "admin_reload":
		if a.busy == "" {
			loadAdminData()
		}
	case "admin_tab":
		setAdminScope(a.scope, hit.Text)
		if hit.Text == "games" && a.busy == "" {
			loadAdminData() // Somebody may have brought new games since then.
		}
	case "admin_platform":
		a.platform, a.left.scroll = hit.Text, 0
	case "admin_everybody":
		setAdminScope(adminScopeAll, a.tab)
	case "admin_user":
		a.query = ""
		setWindowText(adminSearchHWND, "")
		a.scope = adminScopeAll
		selectAdminUser(hit.Text)
	case "admin_source":
		a.source, a.right.scroll = hit.Text, 0
	case "admin_hide_user":
		toggleAdminHidden(a.selected, hit.Text)
	case "admin_edit_user":
		if _, ok := a.docs[a.selected]; ok {
			setAdminScope(a.selected, "games")
			openAdminForm(hit.Text)
		}
	case "admin_user_screens":
		if _, ok := a.docs[hit.Text]; ok {
			setAdminScope(hit.Text, "screens")
		}
	case "admin_forget":
		if a.busy == "" && confirmAdmin("¿Borrar los datos de este usuario del servidor?\n\nSe borran también los cambios que hiciste solo para esa persona. Si sigue usando Connectel, volverá a aparecer.") {
			key := a.key
			adminWork("Borrando…", func() (func(), error) {
				return func() {
					delete(a.docs, hit.Text)
					a.selected, a.games = "", nil
					loadAdminUsers()
				}, adminOrder(key, "forget", map[string]any{"id": hit.Text}, nil)
			})
		}
	case "admin_edit":
		openAdminForm(hit.Text)
	case "admin_hide":
		toggleAdminHidden(a.scope, hit.Text)
	case "admin_restore":
		if confirmAdmin("¿Dejar este juego como estaba al principio?") {
			changeAdminPolicy(a.scope, "El juego vuelve a estar como antes", func(p *adminPolicy) { delete(p.Games, hit.Text) }, func() {
				if a.form != nil && a.form.game.key == hit.Text {
					openAdminForm(hit.Text)
				}
			})
		}
	case "admin_cover_file", "admin_cover_link", "admin_photo_file", "admin_photo_link":
		addAdminPicture(strings.HasPrefix(hit.Key, "admin_cover"), strings.HasSuffix(hit.Key, "_file"))
	case "admin_cover_reset":
		a.form.cover = ""
	case "admin_photo_reset":
		a.form.photos, a.form.ownPhotos = nil, false
	case "admin_photo_remove":
		photos := slices.Clone(adminFormPhotos())
		if i := int(hit.ID); i < len(photos) {
			photos = slices.Delete(photos, i, i+1)
			a.form.photos, a.form.ownPhotos = photos, len(photos) > 0
			if len(photos) == 0 {
				setActionResult(nil, "Sin fotos propias se ven las originales")
			}
		}
	case "admin_save":
		f, name, about := a.form, readEdit(adminNameHWND), readEdit(adminAboutHWND)
		changeAdminPolicy(a.scope, "Guardado. Les llegará en unos minutos", func(p *adminPolicy) {
			p.Games[f.game.key] = formEdit(f, name, about, p.Games[f.game.key])
		}, nil)
	case "admin_shelf":
		a.screens.HideShelf = !a.screens.HideShelf
	case "admin_hide_tab":
		if i := slices.Index(a.screens.HideTabs, hit.Text); i >= 0 {
			a.screens.HideTabs = slices.Delete(a.screens.HideTabs, i, i+1)
		} else {
			a.screens.HideTabs = append(a.screens.HideTabs, hit.Text)
		}
	case "admin_save_screens":
		s := a.screens
		s.Message, s.ShelfTitle, s.HideTabs = readEdit(adminMessageHWND), readEdit(adminShelfHWND), slices.Clone(s.HideTabs)
		changeAdminPolicy(a.scope, "Guardado. Les llegará en unos minutos", func(p *adminPolicy) { p.Screens = s }, nil)
	}
}
