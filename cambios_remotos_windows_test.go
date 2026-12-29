//go:build windows

package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// isolateRemote gives a test its own key and data folder.
func isolateRemote(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", t.TempDir())
	oldKeys, oldURL, oldState, oldSharing := remotePublicKeys, remoteServerURL, remoteActive.Load(), remoteSharing.Load()
	remotePublicKeys = []string{base64.StdEncoding.EncodeToString(public)}
	remoteActive.Store(nil)
	t.Cleanup(func() {
		remotePublicKeys, remoteServerURL = oldKeys, oldURL
		remoteActive.Store(oldState)
		remoteSharing.Store(oldSharing)
		remoteRevision.Add(1)
		libraryListsRevision++
	})
	return private
}

func signPolicy(key ed25519.PrivateKey, p remotePolicy) *signedPolicy {
	raw, _ := json.Marshal(p)
	return &signedPolicy{p.Version, string(raw), base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte("connectel-policy\n"), raw...)))}
}

func TestRemoteChangesNeedTheKey(t *testing.T) {
	key := isolateRemote(t)
	hide := map[string]gameEdit{"peak": {Hidden: true}}
	_, stranger, _ := ed25519.GenerateKey(nil)
	if applyPolicies(signPolicy(stranger, remotePolicy{Scope: "all", Version: 1, Games: hide}), nil, "") {
		t.Fatal("accepted a change signed by somebody else")
	}
	good := signPolicy(key, remotePolicy{Scope: "all", Version: 2, Games: hide})
	altered := *good
	altered.Payload = strings.Replace(altered.Payload, "peak", "gta6", 1)
	if applyPolicies(&altered, nil, "") {
		t.Fatal("accepted an altered change")
	}
	if applyPolicies(nil, signPolicy(key, remotePolicy{Scope: "somebody", Version: 1, Games: hide}), "me") {
		t.Fatal("accepted the changes of another person")
	}
	if !applyPolicies(good, nil, "") || !removedRemotely(gameFolder{Name: "PEAK", Source: "steam"}) {
		t.Fatal("a good change was not applied")
	}
	if removedRemotely(gameFolder{Name: "PEAK", Source: localSource}) {
		t.Fatal("a game added from the PC was removed")
	}
	if !applyPolicies(signPolicy(key, remotePolicy{Scope: "all", Version: 3}), nil, "") || applyPolicies(good, nil, "") {
		t.Fatal("an old change came back")
	}
}

func TestRemoteHasSeveralKeys(t *testing.T) {
	first := isolateRemote(t)
	public, second, _ := ed25519.GenerateKey(nil)
	remotePublicKeys = append(remotePublicKeys, base64.StdEncoding.EncodeToString(public))
	_, stranger, _ := ed25519.GenerateKey(nil)
	for i, key := range []ed25519.PrivateKey{first, second} {
		if !applyPolicies(signPolicy(key, remotePolicy{Scope: "all", Version: int64(i + 1)}), nil, "") {
			t.Fatalf("key %d was refused", i+1)
		}
	}
	if applyPolicies(signPolicy(stranger, remotePolicy{Scope: "all", Version: 3}), nil, "") {
		t.Fatal("accepted a key that is not in the list")
	}
}

func TestRemoteChangesReachTheLibrary(t *testing.T) {
	key := isolateRemote(t)
	oldEnabled := vaultPrefs.Enabled
	vaultPrefs.Enabled = map[string]bool{"steam": true, "epic": true}
	defer func() { vaultPrefs.Enabled = oldEnabled }()
	peak, hades := gameFolder{Name: "PEAK", Source: "steam", SourceID: "x"}, gameFolder{Name: "Hades II", Source: "epic", SourceID: "y"}
	applyPolicies(signPolicy(key, remotePolicy{Scope: "all", Version: 1, Games: map[string]gameEdit{
		gameGroupingKey(peak): {Name: "Pico", Description: "Subir", Cover: "https://example.com/a.jpg", Photos: []string{"https://example.com/b.jpg"}},
	}}), signPolicy(key, remotePolicy{Scope: "me", Version: 1, Games: map[string]gameEdit{gameGroupingKey(hades): {Hidden: true}}, Screens: screenEdit{HideTabs: []string{"ubisoft"}}}), "me")
	m, ok := cachedGameMetadata(peak)
	if !ok || m.Description != "Subir" || m.Screenshots[0] != "https://example.com/b.jpg" || gameDisplayName(peak) != "Pico" || gameCover(peak) != "https://example.com/a.jpg" || cardGameCover(peak, 200, 100) != "https://example.com/a.jpg" {
		t.Fatalf("not changed: %+v %q %q", m, gameDisplayName(peak), gameCover(peak))
	}
	if got := visibleLibrarySources([]gameFolder{peak, hades}); len(got) != 1 || got[0].Name != "PEAK" {
		t.Fatalf("library: %+v", got)
	}
	if !hiddenTab("ubisoft") || hiddenTab("steam") {
		t.Fatal("tabs")
	}
}

func TestRemoteOnlyTellsPlatformGames(t *testing.T) {
	games := platformGames([]gameFolder{{Name: "PEAK", Source: "steam", InstallPath: `C:\x`}, {Name: "PEAK", Source: "steam"}, {Name: "Chat", Source: "telegram"},
		{Name: "Mío", Source: localSource}, {Name: "Off", Source: "ea"}}, func(s string) bool { return s != "ea" })
	if len(games) != 1 || games[0] != [2]string{"PEAK", "steam"} {
		t.Fatalf("%v", games)
	}
}

func TestPanelKeepsItsLightOverItsButtons(t *testing.T) {
	mouse, changed, previous, lights, animating := glassMouse, glassChanged, glassPrevious, glassLights, glassAnimating
	defer func() {
		glassMouse, glassChanged, glassPrevious, glassLights, glassAnimating = mouse, changed, previous, lights, animating
	}()
	glassLights, glassAnimating, glassPrevious = map[rect]glassLight{}, true, rect{}
	panel, button := rect{0, 0, 400, 400}, rect{20, 20, 120, 60}
	paint := func(x, y int32) (float64, float64) {
		glassFrame++
		glassMouse = point{x, y}
		return glassHoverLevel(panel), glassHoverLevel(button)
	}
	paint(-1000, -1000)
	paint(200, 200)
	if level, _ := paint(200, 200); level > 0.5 {
		t.Fatalf("the light jumped to %.2f", level)
	}
	time.Sleep(glassFade + 20*time.Millisecond)
	for i := range int32(10) { // Quickly in and out of the button.
		glassChanged = time.Now()
		if level, _ := paint(50+150*(i%2), 40); level < 1 {
			t.Fatalf("the panel blinked: %.2f", level)
		}
	}
	paint(50, 40)
	before, _ := paint(50, 40)
	after, _ := paint(-1000, -1000)
	if before != 1 || after < 0.8 {
		t.Fatalf("it went out at once: %.2f %.2f", before, after)
	}
	if _, at := glassLightOf(panel); at != (point{50, 40}) {
		t.Fatalf("the light moved to %v", at)
	}
	time.Sleep(glassFade + 20*time.Millisecond)
	if level, _ := paint(-1000, -1000); level != 0 {
		t.Fatalf("still lit: %.2f", level)
	}
}

func TestChangesForOneApplication(t *testing.T) {
	key := isolateRemote(t)
	hide := map[string]gameEdit{"peak": {Hidden: true}}
	p := remotePolicy{Scope: "all", Version: 1, Screens: screenEdit{Message: "Todos"}, Apps: map[string]remotePolicy{"otra": {Games: hide, Screens: screenEdit{Message: "Otra"}}}}
	if !applyPolicies(signPolicy(key, p), nil, "") || remotePolicyNow().Screens.Message != "Todos" || remoteGameEdit("peak").Hidden {
		t.Fatal("got the changes of another application")
	}
	p.Version, p.Apps[remoteProduct] = 2, remotePolicy{Games: hide, Screens: screenEdit{Message: "Esta"}}
	if !applyPolicies(signPolicy(key, p), nil, "") || remotePolicyNow().Screens.Message != "Esta" || !remoteGameEdit("peak").Hidden {
		t.Fatal("its own changes did not arrive")
	}
}

// The presence and the changes against the real server, which lives with the
// administrator's application. CONNECTEL_TEST_SERVER is the address of one
// started with servidor/local.mjs, and CONNECTEL_TEST_SEED its private key.
func TestSyncWithTheServer(t *testing.T) {
	address, encoded := os.Getenv("CONNECTEL_TEST_SERVER"), os.Getenv("CONNECTEL_TEST_SEED")
	if address == "" {
		t.Skip("CONNECTEL_TEST_SERVER is not set")
	}
	isolateRemote(t)
	seed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	key := ed25519.NewKeyFromSeed(seed)
	remotePublicKeys = []string{base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))}
	remoteServerURL = address
	order := func(action string, fields map[string]any, out any) {
		t.Helper()
		body := map[string]any{"action": action, "at": time.Now().UnixMilli()}
		for name, value := range fields {
			body[name] = value
		}
		raw, _ := json.Marshal(body)
		sig := ed25519.Sign(key, append([]byte("connectel-admin\n"), raw...))
		if err := remoteRequest("POST", "/v1/admin", map[string]string{"payload": string(raw), "sig": base64.StdEncoding.EncodeToString(sig)}, out); err != nil {
			t.Fatal(err)
		}
	}
	type person struct {
		ID, Name, App string
		Total         int
	}
	users := func() map[string]person {
		var answer struct{ Users []person }
		order("users", nil, &answer)
		list := map[string]person{}
		for _, u := range answer.Users {
			list[u.ID] = u
		}
		return list
	}
	before := len(users())
	games := [][2]string{{"PEAK", "steam"}, {"Hades II", "epic"}}
	remoteSharing.Store(false)
	if err := syncRemote("Ana", games); err != nil || len(users()) != before {
		t.Fatal("something was sent without permission", err)
	}
	remoteSharing.Store(true)
	if err := syncRemote("Ana", games); err != nil {
		t.Fatal(err)
	}
	who, _ := readRemoteIdentity()
	if u := users()[who.ID]; u.Name != "Ana" || u.Total != 2 || u.App != remoteAppName() {
		t.Fatalf("%+v", u)
	}
	doc := signPolicy(key, remotePolicy{Scope: who.ID, Version: 1, Games: map[string]gameEdit{"peak": {Hidden: true}}})
	order("publish", map[string]any{"doc": doc.Payload, "sig": doc.Sig}, nil)
	if err := syncRemote("Ana", games); err != nil || !remoteGameEdit("peak").Hidden {
		t.Fatal("the change did not arrive", err)
	}
	remoteActive.Store(nil) // The next start, even without a connection.
	if loadRemoteChanges(); !remoteGameEdit("peak").Hidden {
		t.Fatal("not saved")
	}
	remoteSharing.Store(false)
	if err := syncRemote("Ana", games); err != nil || len(users()) != before {
		t.Fatal("still on the server", err)
	}
	if _, known := readRemoteIdentity(); known || remoteGameEdit("peak").Hidden {
		t.Fatal("still on the PC")
	}
}
