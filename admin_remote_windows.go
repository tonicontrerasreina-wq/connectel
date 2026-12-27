//go:build windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// What every Connectel does with the administrator's server: it receives the
// signed changes, and tells who is connected only once the notice has been
// shown and while the user has not turned it off in Settings.

var (
	adminServerURL = "https://connectel-admin.connectel-app.workers.dev" // Empty: nothing is sent or received.
	// One public key per PC of the administrator. ADMIN_KEY in
	// servidor/wrangler.toml must have the same ones.
	adminPublicKeys = []string{
		"FGiAmdXCZRFEPj5sCcUFQWSD7jIYLGKIWz5RpyLH3/Y=", // PC
		"/2Ed/o06+Mw0OccVVS7X50PZPuOYDwigw7Rn1pmrSRk=", // Portátil
	}
	adminHTTP = &http.Client{Timeout: 25 * time.Second}
	adminWake = make(chan struct{}, 1)
)

const (
	adminScopeAll      = "all"
	adminHelloInterval = 3 * time.Minute
	privacyNotice      = "El administrador puede ver cuándo estás conectado, tu nombre de Telegram y los juegos de tus plataformas."
)

// gameEdit is what the administrator changes in a game. Empty fields keep the
// original information.
type gameEdit struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Cover       string   `json:"cover,omitempty"`
	Photos      []string `json:"photos,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	Original    string   `json:"original,omitempty"` // Name it had, to list it in the panel.
}

func (e gameEdit) empty() bool {
	return e.Name == "" && e.Description == "" && e.Cover == "" && len(e.Photos) == 0 && !e.Hidden
}

type screenEdit struct {
	Message    string   `json:"message,omitempty"`
	ShelfTitle string   `json:"shelf_title,omitempty"`
	HideShelf  bool     `json:"hide_shelf,omitempty"`
	HideTabs   []string `json:"hide_tabs,omitempty"`
}

type adminPolicy struct {
	Scope   string              `json:"scope"`
	Version int64               `json:"version"`
	Games   map[string]gameEdit `json:"games,omitempty"`
	Screens screenEdit          `json:"screens"`
}

type signedPolicy struct {
	Version int64  `json:"version"`
	Payload string `json:"payload"`
	Sig     string `json:"sig"`
}

// adminState is replaced as a whole, so any goroutine may read it.
type adminState struct {
	All, Mine signedPolicy
	merged    adminPolicy
	all, mine adminPolicy
}

var (
	adminActive   atomic.Pointer[adminState]
	adminRevision atomic.Uint64 // Raised with each change; the window follows it.
	adminPainted  uint64
	adminSharing  atomic.Bool
)

func adminPolicyNow() *adminPolicy {
	if s := adminActive.Load(); s != nil {
		return &s.merged
	}
	return &adminPolicy{}
}

func adminGameEdit(key string) gameEdit {
	return adminPolicyNow().Games[key]
}

// removedByAdmin leaves out the games that a person added from their own PC.
func removedByAdmin(g gameFolder) bool {
	return g.Source != localSource && adminGameEdit(gameGroupingKey(g)).Hidden
}

func hiddenTab(source string) bool {
	return slices.Contains(adminPolicyNow().Screens.HideTabs, source)
}

func withAdminEdit(g gameFolder, m gameMetadata) gameMetadata {
	edit := adminGameEdit(gameGroupingKey(g))
	if edit.Name != "" {
		m.Title = edit.Name
	}
	if edit.Description != "" {
		m.Description = edit.Description
	}
	if edit.Cover != "" {
		m.Cover = edit.Cover
	}
	if len(edit.Photos) > 0 {
		m.Screenshots = edit.Photos
	}
	return m
}

// editedShelfArt stops the original drawings from replacing the new ones.
func editedShelfArt(g gameFolder, art shelfArt) shelfArt {
	edit := adminGameEdit(gameGroupingKey(g))
	if edit.Cover != "" {
		art = shelfArt{Logo: art.Logo}
	}
	if edit.Name != "" {
		art.Logo = ""
	}
	return art
}

// signedByAdmin accepts the key of any of the administrator's PCs.
func signedByAdmin(message, sig []byte) bool {
	return slices.ContainsFunc(adminPublicKeys, func(key string) bool {
		pub, err := base64.StdEncoding.DecodeString(key)
		return err == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, message, sig)
	})
}

func openPolicy(doc signedPolicy, scope string) (adminPolicy, error) {
	var p adminPolicy
	sig, err := base64.StdEncoding.DecodeString(doc.Sig)
	if err != nil || !signedByAdmin([]byte("connectel-policy\n"+doc.Payload), sig) {
		return p, errors.New("firma no válida")
	}
	if err := json.Unmarshal([]byte(doc.Payload), &p); err != nil {
		return p, err
	}
	if p.Scope != scope || p.Version < 1 {
		return p, errors.New("el cambio es para otra persona")
	}
	return p, nil
}

func mergePolicies(all, mine adminPolicy) adminPolicy {
	out := adminPolicy{Games: map[string]gameEdit{}, Screens: all.Screens}
	for key, edit := range all.Games {
		out.Games[key] = edit
	}
	for key, edit := range mine.Games {
		base := out.Games[key]
		base.Name, base.Description, base.Cover = nonEmpty(edit.Name, base.Name), nonEmpty(edit.Description, base.Description), nonEmpty(edit.Cover, base.Cover)
		if len(edit.Photos) > 0 {
			base.Photos = edit.Photos
		}
		base.Hidden = base.Hidden || edit.Hidden
		out.Games[key] = base
	}
	s := &out.Screens
	s.Message, s.ShelfTitle = nonEmpty(mine.Screens.Message, s.Message), nonEmpty(mine.Screens.ShelfTitle, s.ShelfTitle)
	s.HideShelf = s.HideShelf || mine.Screens.HideShelf
	s.HideTabs = append(slices.Clone(s.HideTabs), mine.Screens.HideTabs...)
	return out
}

// applyPolicies keeps what is newer and correctly signed. An old answer cannot
// bring back a change that was undone.
func applyPolicies(all, mine *signedPolicy, id string) bool {
	next := adminState{}
	if now := adminActive.Load(); now != nil {
		next = *now
	}
	changed := false
	for _, c := range []struct {
		doc   *signedPolicy
		kept  *signedPolicy
		open  *adminPolicy
		scope string
	}{{all, &next.All, &next.all, adminScopeAll}, {mine, &next.Mine, &next.mine, id}} {
		if c.doc == nil || c.scope == "" {
			continue
		}
		p, err := openPolicy(*c.doc, c.scope)
		if err != nil || p.Version <= c.open.Version {
			continue
		}
		*c.kept, *c.open, changed = *c.doc, p, true
	}
	if changed {
		publishAdminState(next)
	}
	return changed
}

func publishAdminState(next adminState) {
	next.merged = mergePolicies(next.all, next.mine)
	adminActive.Store(&next)
	adminRevision.Add(1)
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
}

// followAdminChanges runs in the window's thread before painting.
func followAdminChanges() {
	revision := adminRevision.Load()
	if revision == adminPainted {
		return
	}
	adminPainted = revision
	libraryListsRevision++
	for key, card := range staticGameCards {
		card.close()
		delete(staticGameCards, key)
	}
	disposeShelf()
	shelf.sorted = time.Time{}
	ns.Lock()
	if hiddenTab(ns.Filter) {
		ns.Filter, ns.ScrollY = "all", 0
	}
	ns.Unlock()
}

func adminDataFolder() string {
	return filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader")
}
func adminCachePath() string    { return filepath.Join(adminDataFolder(), "admin-changes.json") }
func adminIdentityPath() string { return filepath.Join(adminDataFolder(), "admin-presence.json") }

type adminIdentity struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

func readAdminIdentity() (adminIdentity, bool) {
	var who adminIdentity
	raw, err := os.ReadFile(adminIdentityPath())
	return who, err == nil && json.Unmarshal(raw, &who) == nil && who.ID != ""
}

// newAdminIdentity is random: it says nothing about the PC or its owner.
func newAdminIdentity() (adminIdentity, error) {
	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		return adminIdentity{}, err
	}
	who := adminIdentity{ID: hex.EncodeToString(raw[:16]), Secret: hex.EncodeToString(raw[16:])}
	data, _ := json.Marshal(who)
	return who, writeAdminFile(adminIdentityPath(), data)
}

func writeAdminFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func loadAdminChanges() {
	raw, err := os.ReadFile(adminCachePath())
	var saved struct{ All, Mine *signedPolicy }
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return
	}
	who, _ := readAdminIdentity()
	applyPolicies(saved.All, saved.Mine, who.ID)
}

func saveAdminChanges() {
	if s := adminActive.Load(); s != nil {
		if raw, err := json.Marshal(struct{ All, Mine signedPolicy }{s.All, s.Mine}); err == nil {
			_ = writeAdminFile(adminCachePath(), raw)
		}
	}
}

// platformGames is all that is told about the library: title and platform.
// Neither the Telegram chat nor the games added from this PC are included.
func platformGames(folders []gameFolder, enabled func(string) bool) [][2]string {
	seen := map[[2]string]bool{}
	games := [][2]string{}
	for _, g := range folders {
		entry := [2]string{strings.TrimSpace(g.Name), g.Source}
		if g.Source == "telegram" || g.Source == localSource || g.Source == "" || entry[0] == "" || seen[entry] || !enabled(g.Source) {
			continue
		}
		seen[entry] = true
		games = append(games, entry)
	}
	slices.SortFunc(games, func(a, b [2]string) int { return strings.Compare(a[1]+"|"+a[0], b[1]+"|"+b[0]) })
	return games
}

func adminRequest(method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, adminServerURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Connectel")
	resp, err := adminHTTP.Do(req)
	if err != nil {
		return errors.New("No se pudo conectar con el servidor de Connectel.")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var refused struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &refused) == nil && refused.Error != "" {
			return errors.New(refused.Error)
		}
		return fmt.Errorf("El servidor de Connectel respondió %d.", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

type policyAnswer struct {
	NeedGames bool          `json:"needGames"`
	All       *signedPolicy `json:"all"`
	Mine      *signedPolicy `json:"mine"`
}

// syncAdmin asks for changes and, when it is allowed, says "I am here".
func syncAdmin(name string, games [][2]string) error {
	state := adminActive.Load()
	if state == nil {
		state = &adminState{}
	}
	var answer policyAnswer
	who, known := readAdminIdentity()
	if !adminSharing.Load() {
		if known {
			// Turned off: the server forgets this person, and so does this PC.
			if err := adminRequest(http.MethodPost, "/v1/forget", who, nil); err != nil {
				return err
			}
			if err := os.Remove(adminIdentityPath()); err != nil {
				return err
			}
			next := *state
			next.Mine, next.mine = signedPolicy{}, adminPolicy{}
			publishAdminState(next)
			state = &next
			saveAdminChanges()
		}
		if err := adminRequest(http.MethodGet, fmt.Sprintf("/v1/policy?have=%d", state.all.Version), nil, &answer); err != nil {
			return err
		}
	} else {
		if !known {
			var err error
			if who, err = newAdminIdentity(); err != nil {
				return err
			}
		}
		raw, _ := json.Marshal(games)
		hash := sha256.Sum256(raw)
		body := map[string]any{"id": who.ID, "secret": who.Secret, "name": name, "app": appVersion, "hash": hex.EncodeToString(hash[:]), "all": state.all.Version, "mine": state.mine.Version}
		if err := adminRequest(http.MethodPost, "/v1/hello", body, &answer); err != nil {
			return err
		}
		if answer.NeedGames && adminSharing.Load() {
			body["games"] = games
			if err := adminRequest(http.MethodPost, "/v1/hello", body, &answer); err != nil {
				return err
			}
		}
	}
	if applyPolicies(answer.All, answer.Mine, who.ID) {
		saveAdminChanges()
	}
	return nil
}

func pollAdmin() {
	if adminServerURL == "" {
		return
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-uiStop:
			return
		case <-timer.C:
		case <-adminWake:
		}
		ns.RLock()
		name, folders := ns.Status.User, ns.Folders
		ns.RUnlock()
		_ = syncAdmin(name, platformGames(folders, vaultSourceEnabled)) // Tried again later.
		timer.Reset(adminHelloInterval)
	}
}

func wakeAdmin() {
	select {
	case adminWake <- struct{}{}:
	default:
	}
}

// ---- Notice and setting -----------------------------------------------------

var privacyBarSince time.Time

func updateAdminSharing() {
	adminSharing.Store(adminServerURL != "" && vaultPrefs.PrivacyNoticeSeen && !vaultPrefs.HideFromAdmin)
}

func savePrivacy(change func(*vaultPreferences)) {
	next := vaultPrefs
	change(&next)
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	updateAdminSharing()
	wakeAdmin()
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func privacyBarPending() bool { return adminServerURL != "" && !vaultPrefs.PrivacyNoticeSeen }

// drawPrivacyBar stays until it is answered. Nothing is sent before that.
func drawPrivacyBar(hdc uintptr, w, h int) {
	r := rect{236, int32(h - 62), int32(w - 24), int32(h - 16)}
	roundFill(hdc, r, cPanel2, 14)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.35), 1, 14)
	closing := rect{r.Right - 44, r.Top + 6, r.Right - 8, r.Bottom - 6}
	hide := rect{closing.Left - 126, r.Top + 6, closing.Left - 6, r.Bottom - 6}
	text(hdc, privacyNotice, rect{r.Left + 18, r.Top, hide.Left - 12, r.Bottom}, fontSmall, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	drawSettingsButton(hdc, hide, "No aparecer", "privacy_hide", false)
	text(hdc, "×", closing, fontCard, glassMix(cMuted, cText, glassHoverLevel(closing)), dtCenter|dtVCenter|dtSingleLine)
	actionHits = append(actionHits, hitRect{R: closing, Key: "privacy_close"})
}

func drawPrivacySettings(hdc uintptr, x, right int32) {
	text(hdc, "Privacidad", rect{x, 117, right - 20, 151}, fontCard, cText, dtSingleLine|dtVCenter)
	text(hdc, privacyNotice+" No ve tus contraseñas, tus mensajes, tus fotos ni los juegos que añades desde tu PC.", rect{x, 161, right - 22, 245}, fontBody, cMuted, dtWordBreak)
	label := "✓ Aparecer en la lista del administrador"
	if vaultPrefs.HideFromAdmin {
		label = "No apareces en la lista"
	}
	drawSettingsButton(hdc, rect{x, 263, right - 20, 302}, label, "privacy_toggle", !vaultPrefs.HideFromAdmin)
	text(hdc, "Si lo desactivas, tus datos se borran del servidor. Connectel funciona igual.", rect{x, 314, right - 20, 356}, fontSmall, cMuted, dtWordBreak)
	text(hdc, "El administrador también puede cambiar u ocultar juegos y apartados dentro de Connectel. Eso no desinstala nada ni toca tus cuentas.", rect{x, 366, right - 20, 420}, fontSmall, cMuted, dtWordBreak)
}

func handlePrivacyAction(key string) bool {
	switch key {
	case "privacy_close":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen = true })
	case "privacy_hide":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen, p.HideFromAdmin = true, true })
		setActionResult(nil, "No aparecerás. Puedes cambiarlo en Ajustes › Privacidad")
	case "privacy_toggle":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen, p.HideFromAdmin = true, !p.HideFromAdmin })
	case "vault_privacy":
		settingsSource, guideVisible = "privacy", false
		pInvalidateRect.Call(mainHWND, 0, 0)
	case "admin_message_close":
		savePrivacy(func(p *vaultPreferences) { p.ClosedMessage = messageMark(adminPolicyNow().Screens.Message) })
	default:
		return false
	}
	return true
}

func messageMark(message string) string {
	sum := sha256.Sum256([]byte(message))
	return hex.EncodeToString(sum[:8])
}

// drawAdminMessage returns the height it takes.
func drawAdminMessage(hdc uintptr, top, w int) int {
	message := adminPolicyNow().Screens.Message
	if message == "" || vaultPrefs.ClosedMessage == messageMark(message) {
		return 0
	}
	r := rect{236, int32(top - 4), int32(w - 24), int32(top + 34)}
	roundFill(hdc, r, glassMix(cPanel2, cAccent, 0.22), 14)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.5), 1, 14)
	closing := rect{r.Right - 42, r.Top + 2, r.Right - 8, r.Bottom - 2}
	text(hdc, message, rect{r.Left + 18, r.Top, closing.Left - 8, r.Bottom}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	text(hdc, "×", closing, fontCard, glassMix(cMuted, cText, glassHoverLevel(closing)), dtCenter|dtVCenter|dtSingleLine)
	actionHits = append(actionHits, hitRect{R: closing, Key: "admin_message_close"})
	return 46
}
