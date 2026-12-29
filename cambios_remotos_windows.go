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

// What Connectel does with the administrator's server, which is managed from
// another application: it receives the signed changes, and tells who is connected only once the notice has been
// shown and while the user has not turned it off in Settings.

var (
	remoteServerURL = "https://connectel-admin.connectel-app.workers.dev" // Empty: nothing is sent or received.
	// Whoever has one of these keys can send changes. The private ones are not
	// here: this application can only check a signature, never create one.
	remotePublicKeys = []string{
		"FGiAmdXCZRFEPj5sCcUFQWSD7jIYLGKIWz5RpyLH3/Y=", // PC
		"/2Ed/o06+Mw0OccVVS7X50PZPuOYDwigw7Rn1pmrSRk=", // Portátil
	}
	remoteHTTP = &http.Client{Timeout: 25 * time.Second}
	remoteWake = make(chan struct{}, 1)
)

const (
	remoteProduct       = "connectel" // Its section in the changes for everybody.
	remoteScopeAll      = "all"
	remoteHelloInterval = 3 * time.Minute
	privacyNotice       = "El administrador puede ver cuándo estás conectado, tu nombre de Telegram y los juegos de tus plataformas."
)

// gameEdit is what the administrator changes in a game. Empty fields keep the
// original information.
type gameEdit struct {
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Cover       string   `json:"cover,omitempty"`
	Photos      []string `json:"photos,omitempty"`
	Hidden      bool     `json:"hidden,omitempty"`
	Original    string   `json:"original,omitempty"` // Name it had.
}

type screenEdit struct {
	Message    string   `json:"message,omitempty"`
	ShelfTitle string   `json:"shelf_title,omitempty"`
	HideShelf  bool     `json:"hide_shelf,omitempty"`
	HideTabs   []string `json:"hide_tabs,omitempty"`
}

type remotePolicy struct {
	Scope   string              `json:"scope"`
	Version int64               `json:"version"`
	Games   map[string]gameEdit `json:"games,omitempty"`
	Screens screenEdit          `json:"screens"`
	// Changes for only one of the applications.
	Apps map[string]remotePolicy `json:"apps,omitempty"`
}

type signedPolicy struct {
	Version int64  `json:"version"`
	Payload string `json:"payload"`
	Sig     string `json:"sig"`
}

// remoteState is replaced as a whole, so any goroutine may read it.
type remoteState struct {
	All, Mine signedPolicy
	merged    remotePolicy
	all, mine remotePolicy
}

var (
	remoteActive   atomic.Pointer[remoteState]
	remoteRevision atomic.Uint64 // Raised with each change; the window follows it.
	remotePainted  uint64
	remoteSharing  atomic.Bool
)

func remotePolicyNow() *remotePolicy {
	if s := remoteActive.Load(); s != nil {
		return &s.merged
	}
	return &remotePolicy{}
}

func remoteGameEdit(key string) gameEdit {
	return remotePolicyNow().Games[key]
}

// removedRemotely leaves out the games that a person added from their own PC.
func removedRemotely(g gameFolder) bool {
	return g.Source != localSource && remoteGameEdit(gameGroupingKey(g)).Hidden
}

func hiddenTab(source string) bool {
	return slices.Contains(remotePolicyNow().Screens.HideTabs, source)
}

func withRemoteEdit(g gameFolder, m gameMetadata) gameMetadata {
	edit := remoteGameEdit(gameGroupingKey(g))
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
	edit := remoteGameEdit(gameGroupingKey(g))
	if edit.Cover != "" {
		art = shelfArt{Logo: art.Logo}
	}
	if edit.Name != "" {
		art.Logo = ""
	}
	return art
}

// signedByOwner accepts the key of any of the administrator's PCs.
func signedByOwner(message, sig []byte) bool {
	return slices.ContainsFunc(remotePublicKeys, func(key string) bool {
		pub, err := base64.StdEncoding.DecodeString(key)
		return err == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, message, sig)
	})
}

func openPolicy(doc signedPolicy, scope string) (remotePolicy, error) {
	var p remotePolicy
	sig, err := base64.StdEncoding.DecodeString(doc.Sig)
	if err != nil || !signedByOwner([]byte("connectel-policy\n"+doc.Payload), sig) {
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

func mergePolicies(all, mine remotePolicy) remotePolicy {
	out := remotePolicy{Games: map[string]gameEdit{}, Screens: all.Screens}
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
	next := remoteState{}
	if now := remoteActive.Load(); now != nil {
		next = *now
	}
	changed := false
	for _, c := range []struct {
		doc   *signedPolicy
		kept  *signedPolicy
		open  *remotePolicy
		scope string
	}{{all, &next.All, &next.all, remoteScopeAll}, {mine, &next.Mine, &next.mine, id}} {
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
		publishRemoteState(next)
	}
	return changed
}

func publishRemoteState(next remoteState) {
	next.merged = mergePolicies(mergePolicies(next.all, next.all.Apps[remoteProduct]), next.mine)
	remoteActive.Store(&next)
	remoteRevision.Add(1)
	if mainHWND != 0 {
		pPostMessageW.Call(mainHWND, wmAppRefresh, 0, 0)
	}
}

// followRemoteChanges runs in the window's thread before painting.
func followRemoteChanges() {
	revision := remoteRevision.Load()
	if revision == remotePainted {
		return
	}
	remotePainted = revision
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

func remoteDataFolder() string {
	return filepath.Join(os.Getenv("APPDATA"), "TelegramFileDownloader")
}

// The names of these files are the old ones, so nobody has to register again.
func remoteCachePath() string    { return filepath.Join(remoteDataFolder(), "admin-changes.json") }
func remoteIdentityPath() string { return filepath.Join(remoteDataFolder(), "admin-presence.json") }

type remoteIdentity struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

func readRemoteIdentity() (remoteIdentity, bool) {
	var who remoteIdentity
	raw, err := os.ReadFile(remoteIdentityPath())
	return who, err == nil && json.Unmarshal(raw, &who) == nil && who.ID != ""
}

// newRemoteIdentity is random: it says nothing about the PC or its owner.
func newRemoteIdentity() (remoteIdentity, error) {
	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		return remoteIdentity{}, err
	}
	who := remoteIdentity{ID: hex.EncodeToString(raw[:16]), Secret: hex.EncodeToString(raw[16:])}
	data, _ := json.Marshal(who)
	return who, writeRemoteFile(remoteIdentityPath(), data)
}

func writeRemoteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

func loadRemoteChanges() {
	raw, err := os.ReadFile(remoteCachePath())
	var saved struct{ All, Mine *signedPolicy }
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		return
	}
	who, _ := readRemoteIdentity()
	applyPolicies(saved.All, saved.Mine, who.ID)
}

func saveRemoteChanges() {
	if s := remoteActive.Load(); s != nil {
		if raw, err := json.Marshal(struct{ All, Mine signedPolicy }{s.All, s.Mine}); err == nil {
			_ = writeRemoteFile(remoteCachePath(), raw)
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

func remoteRequest(method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, remoteServerURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Connectel")
	resp, err := remoteHTTP.Do(req)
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

// syncRemote asks for changes and, when it is allowed, says "I am here".
func syncRemote(name string, games [][2]string) error {
	state := remoteActive.Load()
	if state == nil {
		state = &remoteState{}
	}
	var answer policyAnswer
	who, known := readRemoteIdentity()
	if !remoteSharing.Load() {
		if known {
			// Turned off: the server forgets this person, and so does this PC.
			if err := remoteRequest(http.MethodPost, "/v1/forget", who, nil); err != nil {
				return err
			}
			if err := os.Remove(remoteIdentityPath()); err != nil {
				return err
			}
			next := *state
			next.Mine, next.mine = signedPolicy{}, remotePolicy{}
			publishRemoteState(next)
			state = &next
			saveRemoteChanges()
		}
		if err := remoteRequest(http.MethodGet, fmt.Sprintf("/v1/policy?have=%d", state.all.Version), nil, &answer); err != nil {
			return err
		}
	} else {
		if !known {
			var err error
			if who, err = newRemoteIdentity(); err != nil {
				return err
			}
		}
		raw, _ := json.Marshal(games)
		hash := sha256.Sum256(raw)
		body := map[string]any{"id": who.ID, "secret": who.Secret, "name": name, "app": remoteAppName(), "hash": hex.EncodeToString(hash[:]), "all": state.all.Version, "mine": state.mine.Version}
		if err := remoteRequest(http.MethodPost, "/v1/hello", body, &answer); err != nil {
			return err
		}
		if answer.NeedGames && remoteSharing.Load() {
			body["games"] = games
			if err := remoteRequest(http.MethodPost, "/v1/hello", body, &answer); err != nil {
				return err
			}
		}
	}
	if applyPolicies(answer.All, answer.Mine, who.ID) {
		saveRemoteChanges()
	}
	return nil
}

// remoteAppName is what the server keeps of the application, up to 16 letters.
func remoteAppName() string { return appVersion }

func pollRemote() {
	if remoteServerURL == "" {
		return
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-uiStop:
			return
		case <-timer.C:
		case <-remoteWake:
		}
		ns.RLock()
		name, folders := ns.Status.User, ns.Folders
		ns.RUnlock()
		_ = syncRemote(name, platformGames(folders, vaultSourceEnabled)) // Tried again later.
		timer.Reset(remoteHelloInterval)
	}
}

func wakeRemote() {
	select {
	case remoteWake <- struct{}{}:
	default:
	}
}

// ---- Notice and setting -----------------------------------------------------

var privacyBarSince time.Time

func updateRemoteSharing() {
	remoteSharing.Store(remoteServerURL != "" && vaultPrefs.PrivacyNoticeSeen && !vaultPrefs.HideFromServer)
}

func savePrivacy(change func(*vaultPreferences)) {
	next := vaultPrefs
	change(&next)
	if err := saveVaultPreferences(vaultPreferencesPath(), next); err != nil {
		setActionResult(err, "")
		return
	}
	vaultPrefs = next
	updateRemoteSharing()
	wakeRemote()
	pInvalidateRect.Call(mainHWND, 0, 0)
}

func privacyBarPending() bool { return remoteServerURL != "" && !vaultPrefs.PrivacyNoticeSeen }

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
	if vaultPrefs.HideFromServer {
		label = "No apareces en la lista"
	}
	drawSettingsButton(hdc, rect{x, 263, right - 20, 302}, label, "privacy_toggle", !vaultPrefs.HideFromServer)
	text(hdc, "Si lo desactivas, tus datos se borran del servidor. Connectel funciona igual.", rect{x, 314, right - 20, 356}, fontSmall, cMuted, dtWordBreak)
	text(hdc, "El administrador también puede cambiar u ocultar juegos y apartados dentro de Connectel. Eso no desinstala nada ni toca tus cuentas.", rect{x, 366, right - 20, 420}, fontSmall, cMuted, dtWordBreak)
}

func handlePrivacyAction(key string) bool {
	switch key {
	case "privacy_close":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen = true })
	case "privacy_hide":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen, p.HideFromServer = true, true })
		setActionResult(nil, "No aparecerás. Puedes cambiarlo en Ajustes › Privacidad")
	case "privacy_toggle":
		savePrivacy(func(p *vaultPreferences) { p.PrivacyNoticeSeen, p.HideFromServer = true, !p.HideFromServer })
	case "vault_privacy":
		settingsSource, guideVisible = "privacy", false
		pInvalidateRect.Call(mainHWND, 0, 0)
	case "message_close":
		savePrivacy(func(p *vaultPreferences) { p.ClosedMessage = messageMark(remotePolicyNow().Screens.Message) })
	default:
		return false
	}
	return true
}

func messageMark(message string) string {
	sum := sha256.Sum256([]byte(message))
	return hex.EncodeToString(sum[:8])
}

// drawRemoteMessage returns the height it takes.
func drawRemoteMessage(hdc uintptr, top, w int) int {
	message := remotePolicyNow().Screens.Message
	if message == "" || vaultPrefs.ClosedMessage == messageMark(message) {
		return 0
	}
	r := rect{236, int32(top - 4), int32(w - 24), int32(top + 34)}
	roundFill(hdc, r, glassMix(cPanel2, cAccent, 0.22), 14)
	strokeRound(hdc, r, glassMix(cLine, cAccent2, 0.5), 1, 14)
	closing := rect{r.Right - 42, r.Top + 2, r.Right - 8, r.Bottom - 2}
	text(hdc, message, rect{r.Left + 18, r.Top, closing.Left - 8, r.Bottom}, fontBody, cText, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	text(hdc, "×", closing, fontCard, glassMix(cMuted, cText, glassHoverLevel(closing)), dtCenter|dtVCenter|dtSingleLine)
	actionHits = append(actionHits, hitRect{R: closing, Key: "message_close"})
	return 46
}
