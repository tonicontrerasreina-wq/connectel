//go:build windows

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
	"unsafe"
)

// The administrator is whoever has the private key, not whoever knows the
// keyboard shortcut: this source code is public. Each PC of the administrator
// has its own key, encrypted by Windows for that account and with the
// password. Without the file the shortcut does nothing.

const adminKeyRounds = 600000

type adminKeyFile struct {
	Salt []byte `json:"salt"`
	Data []byte `json:"data"`
}

var errAdminPassword = errors.New("Contraseña incorrecta.")

func adminKeyPath() string { return filepath.Join(adminDataFolder(), "admin.key") }

func hasAdminKey() bool {
	info, err := os.Stat(adminKeyPath())
	return err == nil && info.Mode().IsRegular()
}

type dataBlob struct {
	size uint32
	data *byte
}

func blobOf(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{uint32(len(b)), &b[0]}
}

// protectData encrypts or decrypts with the Windows account (DPAPI).
func protectData(data, entropy []byte, encrypt bool) ([]byte, error) {
	name := "CryptUnprotectData"
	if encrypt {
		name = "CryptProtectData"
	}
	in, extra, out := blobOf(data), blobOf(entropy), dataBlob{}
	const noPrompt = 1
	ok, _, err := syscall.NewLazyDLL("crypt32.dll").NewProc(name).Call(uintptr(unsafe.Pointer(&in)), 0, uintptr(unsafe.Pointer(&extra)), 0, 0, noPrompt, uintptr(unsafe.Pointer(&out)))
	if ok == 0 {
		return nil, err
	}
	defer syscall.NewLazyDLL("kernel32.dll").NewProc("LocalFree").Call(uintptr(unsafe.Pointer(out.data)))
	return bytes.Clone(unsafe.Slice(out.data, out.size)), nil
}

func createAdminKey(path, password string) (string, error) {
	if _, err := os.Stat(path); err == nil {
		return "", errors.New("ya hay una llave de administrador")
	}
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	entropy, err := pbkdf2.Key(sha256.New, password, salt, adminKeyRounds, 32)
	if err != nil {
		return "", err
	}
	data, err := protectData(private.Seed(), entropy, true)
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(adminKeyFile{salt, data})
	return base64.StdEncoding.EncodeToString(public), writeAdminFile(path, raw)
}

func openAdminKey(path, password string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file adminKeyFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	entropy, err := pbkdf2.Key(sha256.New, password, file.Salt, adminKeyRounds, 32)
	if err != nil {
		return nil, err
	}
	seed, err := protectData(file.Data, entropy, false)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errAdminPassword
	}
	key := ed25519.NewKeyFromSeed(seed)
	if !slices.Contains(adminPublicKeys, base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))) {
		return nil, errors.New("Esta llave no es la del administrador de Connectel.")
	}
	return key, nil
}

func adminOrder(key ed25519.PrivateKey, action string, fields map[string]any, out any) error {
	order := map[string]any{"action": action, "at": time.Now().UnixMilli()}
	for name, value := range fields {
		order[name] = value
	}
	raw, err := json.Marshal(order)
	if err != nil {
		return err
	}
	sig := ed25519.Sign(key, append([]byte("connectel-admin\n"), raw...))
	return adminRequest("POST", "/v1/admin", map[string]string{"payload": string(raw), "sig": base64.StdEncoding.EncodeToString(sig)}, out)
}

func publishPolicy(key ed25519.PrivateKey, p adminPolicy) (signedPolicy, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return signedPolicy{}, err
	}
	doc := signedPolicy{p.Version, string(raw), base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte("connectel-policy\n"), raw...)))}
	return doc, adminOrder(key, "publish", map[string]any{"doc": doc.Payload, "sig": doc.Sig}, nil)
}

// uploadPicture sends a picture of this PC as a JPEG of a reasonable size.
func uploadPicture(key ed25519.PrivateKey, path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || info.Size() > 40<<20 {
		return "", errors.New("No se pudo leer la imagen, o es demasiado grande.")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, size := range []int{1920, 1280, 960} {
		bmp := decodeArtworkSized(raw, size, size)
		if bmp == nil {
			return "", errors.New("Elige una imagen JPG, PNG o WebP.")
		}
		img := image.NewRGBA(image.Rect(0, 0, bmp.width, bmp.height))
		for i := 0; i+3 < len(bmp.pixels); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = bmp.pixels[i+2], bmp.pixels[i+1], bmp.pixels[i], 255
		}
		var out bytes.Buffer
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 88}); err != nil {
			return "", err
		}
		if out.Len() > 1300<<10 {
			continue
		}
		var answer struct {
			URL string `json:"url"`
		}
		err := adminOrder(key, "image", map[string]any{"data": base64.StdEncoding.EncodeToString(out.Bytes())}, &answer)
		return answer.URL, err
	}
	return "", errors.New("La imagen es demasiado grande.")
}

// ---- Secret shortcut ----------------------------------------------------------

const adminTaps, adminTapWindow = 3, 2 * time.Second

var adminTapped []time.Time

// adminShortcut wants Ctrl + Shift + F9 three times in two seconds. Windows does
// not use it, it only counts inside Connectel, and it leaves out Alt and the
// Windows key, which belong to the system.
func adminShortcut(key uintptr, repeated, ctrl, shift, alt bool, now time.Time) bool {
	if key != 0x78 || !ctrl || !shift || alt {
		if key != 0x10 && key != 0x11 {
			adminTapped = nil
		}
		return false
	}
	if repeated {
		return false
	}
	adminTapped = append(adminTapped, now)
	if n := len(adminTapped) - adminTaps; n > 0 {
		adminTapped = adminTapped[n:]
	}
	if len(adminTapped) < adminTaps || now.Sub(adminTapped[0]) > adminTapWindow {
		return false
	}
	adminTapped = nil
	return true
}
