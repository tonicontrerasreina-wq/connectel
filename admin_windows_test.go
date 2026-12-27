//go:build windows

package main

import (
	"bufio"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// isolateAdmin gives a test its own key and data folder.
func isolateAdmin(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APPDATA", t.TempDir())
	oldKey, oldURL, oldState, oldSharing := adminPublicKeyBase64, adminServerURL, adminActive.Load(), adminSharing.Load()
	adminPublicKeyBase64 = base64.StdEncoding.EncodeToString(public)
	adminActive.Store(nil)
	t.Cleanup(func() {
		adminPublicKeyBase64, adminServerURL = oldKey, oldURL
		adminActive.Store(oldState)
		adminSharing.Store(oldSharing)
		adminRevision.Add(1)
		libraryListsRevision++
	})
	return private
}

func signPolicy(key ed25519.PrivateKey, p adminPolicy) *signedPolicy {
	raw, _ := json.Marshal(p)
	return &signedPolicy{p.Version, string(raw), base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte("connectel-policy\n"), raw...)))}
}

func TestAdminChangesNeedTheKey(t *testing.T) {
	key := isolateAdmin(t)
	hide := map[string]gameEdit{"peak": {Hidden: true}}
	_, stranger, _ := ed25519.GenerateKey(nil)
	if applyPolicies(signPolicy(stranger, adminPolicy{Scope: "all", Version: 1, Games: hide}), nil, "") {
		t.Fatal("accepted a change signed by somebody else")
	}
	good := signPolicy(key, adminPolicy{Scope: "all", Version: 2, Games: hide})
	altered := *good
	altered.Payload = strings.Replace(altered.Payload, "peak", "gta6", 1)
	if applyPolicies(&altered, nil, "") {
		t.Fatal("accepted an altered change")
	}
	if applyPolicies(nil, signPolicy(key, adminPolicy{Scope: "somebody", Version: 1, Games: hide}), "me") {
		t.Fatal("accepted the changes of another person")
	}
	if !applyPolicies(good, nil, "") || !removedByAdmin(gameFolder{Name: "PEAK", Source: "steam"}) {
		t.Fatal("a good change was not applied")
	}
	if removedByAdmin(gameFolder{Name: "PEAK", Source: localSource}) {
		t.Fatal("a game added from the PC was removed")
	}
	if !applyPolicies(signPolicy(key, adminPolicy{Scope: "all", Version: 3}), nil, "") || applyPolicies(good, nil, "") {
		t.Fatal("an old change came back")
	}
}

func TestAdminChangesReachTheLibrary(t *testing.T) {
	key := isolateAdmin(t)
	oldEnabled := vaultPrefs.Enabled
	vaultPrefs.Enabled = map[string]bool{"steam": true, "epic": true}
	defer func() { vaultPrefs.Enabled = oldEnabled }()
	peak, hades := gameFolder{Name: "PEAK", Source: "steam", SourceID: "x"}, gameFolder{Name: "Hades II", Source: "epic", SourceID: "y"}
	applyPolicies(signPolicy(key, adminPolicy{Scope: "all", Version: 1, Games: map[string]gameEdit{
		gameGroupingKey(peak): {Name: "Pico", Description: "Subir", Cover: "https://example.com/a.jpg", Photos: []string{"https://example.com/b.jpg"}},
	}}), signPolicy(key, adminPolicy{Scope: "me", Version: 1, Games: map[string]gameEdit{gameGroupingKey(hades): {Hidden: true}}, Screens: screenEdit{HideTabs: []string{"ubisoft"}}}), "me")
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

func TestAdminKeyNeedsThePassword(t *testing.T) {
	isolateAdmin(t)
	if hasAdminKey() {
		t.Fatal("there is a key in an empty folder")
	}
	public, err := createAdminKey(adminKeyPath(), "correcta")
	if err != nil {
		t.Fatal(err)
	}
	adminPublicKeyBase64 = public
	if _, err := openAdminKey(adminKeyPath(), "otra"); !errors.Is(err, errAdminPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	if _, err := openAdminKey(adminKeyPath(), "correcta"); err != nil {
		t.Fatal(err)
	}
	if _, err := createAdminKey(adminKeyPath(), "x"); err == nil {
		t.Fatal("the key was replaced")
	}
}

func TestAdminShortcut(t *testing.T) {
	now := time.Now()
	press := func(after time.Duration, ctrl, shift, alt bool) bool {
		return adminShortcut(0x78, false, ctrl, shift, alt, now.Add(after))
	}
	for _, c := range []struct {
		name string
		got  bool
		want bool
	}{
		{"three", !press(0, true, true, false) && !press(300*time.Millisecond, true, true, false) && press(600*time.Millisecond, true, true, false), true},
		{"slow", press(0, true, true, false) || press(1500*time.Millisecond, true, true, false) || press(3*time.Second, true, true, false), false},
	} {
		adminTapped = nil
		if c.got != c.want {
			t.Error(c.name)
		}
	}
	if press(0, true, false, false) || press(0, true, true, true) || adminTapped != nil {
		t.Error("other keys count")
	}
}

func TestAdminOnlyTellsPlatformGames(t *testing.T) {
	games := platformGames([]gameFolder{{Name: "PEAK", Source: "steam", InstallPath: `C:\x`}, {Name: "PEAK", Source: "steam"}, {Name: "Chat", Source: "telegram"},
		{Name: "Mío", Source: localSource}, {Name: "Off", Source: "ea"}}, func(s string) bool { return s != "ea" })
	if len(games) != 1 || games[0] != [2]string{"PEAK", "steam"} {
		t.Fatalf("%v", games)
	}
}

// startAdminServer runs the real worker on this PC.
func startAdminServer(t *testing.T) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	cmd := exec.Command(node, filepath.Join("servidor", "local.mjs"), "0", adminPublicKeyBase64)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	line, _ := bufio.NewReader(out).ReadString('\n')
	port, ok := strings.CutPrefix(strings.TrimSpace(line), "puerto ")
	if !ok {
		t.Skip("this node cannot run the test server")
	}
	adminServerURL = "http://127.0.0.1:" + port
}

func TestAdminServer(t *testing.T) {
	key := isolateAdmin(t)
	startAdminServer(t)
	games := [][2]string{{"PEAK", "steam"}, {"Hades II", "epic"}}
	users := func() []adminUser {
		var answer struct{ Users []adminUser }
		if err := adminOrder(key, "users", nil, &answer); err != nil {
			t.Fatal(err)
		}
		return answer.Users
	}
	// Without permission only the changes are asked for.
	adminSharing.Store(false)
	if err := syncAdmin("Ana", games); err != nil || len(users()) != 0 {
		t.Fatal("something was sent without permission", err)
	}
	adminSharing.Store(true)
	if err := syncAdmin("Ana", games); err != nil {
		t.Fatal(err)
	}
	list := users()
	if len(list) != 1 || list[0].Name != "Ana" || list[0].Total != 2 {
		t.Fatalf("%+v", list)
	}
	who, _ := readAdminIdentity()
	if who.ID != list[0].ID {
		t.Fatal("identifier")
	}
	if err := adminRequest("POST", "/v1/hello", map[string]any{"id": who.ID, "secret": strings.Repeat("0", 64), "name": "Otro"}, nil); err == nil {
		t.Fatal("somebody else used the identifier")
	}
	_, stranger, _ := ed25519.GenerateKey(nil)
	if adminOrder(stranger, "users", nil, nil) == nil {
		t.Fatal("a stranger saw the users")
	}
	if _, err := publishPolicy(stranger, adminPolicy{Scope: "all", Version: 1}); err == nil {
		t.Fatal("a stranger published")
	}
	hide := map[string]gameEdit{"peak": {Hidden: true}}
	if _, err := publishPolicy(key, adminPolicy{Scope: "all", Version: 1, Screens: screenEdit{Message: "Hola"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := publishPolicy(key, adminPolicy{Scope: "all", Version: 1}); err == nil {
		t.Fatal("a change was overwritten")
	}
	if _, err := publishPolicy(key, adminPolicy{Scope: who.ID, Version: 1, Games: hide}); err != nil {
		t.Fatal(err)
	}
	if err := syncAdmin("Ana", games); err != nil || adminPolicyNow().Screens.Message != "Hola" || !adminGameEdit("peak").Hidden {
		t.Fatal("the changes did not arrive", err)
	}
	// They are kept for the next start, even without a connection.
	adminActive.Store(nil)
	if loadAdminChanges(); adminPolicyNow().Screens.Message != "Hola" || !adminGameEdit("peak").Hidden {
		t.Fatal("not saved")
	}
	var catalog struct {
		Games []struct {
			Name  string
			Users int
		}
	}
	if err := adminOrder(key, "catalog", nil, &catalog); err != nil || len(catalog.Games) != 2 || catalog.Games[0].Users != 1 {
		t.Fatal(catalog, err)
	}
	picture := filepath.Join(t.TempDir(), "a.png")
	f, _ := os.Create(picture)
	png.Encode(f, image.NewRGBA(image.Rect(0, 0, 2400, 1200)))
	f.Close()
	address, err := uploadPicture(key, picture)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := adminHTTP.Get(address)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal("picture", err)
	}
	cfg, _, err := image.DecodeConfig(resp.Body)
	resp.Body.Close()
	if err != nil || cfg.Width != 1920 {
		t.Fatal(cfg, err)
	}
	// Turning it off removes everything about the person.
	adminSharing.Store(false)
	if err := syncAdmin("Ana", games); err != nil || len(users()) != 0 {
		t.Fatal("still on the server", err)
	}
	if _, known := readAdminIdentity(); known || adminGameEdit("peak").Hidden {
		t.Fatal("still on the PC")
	}
}
