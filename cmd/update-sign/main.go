package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type manifest struct {
	Version      string `json:"version"`
	URL          string `json:"url"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	Channel      string `json:"channel"`
	Architecture string `json:"architecture"`
	Signature    string `json:"signature,omitempty"`
}

func payload(m manifest) []byte {
	return []byte(strings.Join([]string{m.Version, m.URL, m.SHA256,
		strconv.FormatInt(m.Size, 10), m.Channel, m.Architecture}, "\n") + "\n")
}

func main() {
	generate := flag.Bool("generate", false, "generate an Ed25519 publisher key")
	verify := flag.Bool("verify", false, "verify a signed update manifest")
	keyPath := flag.String("key", "", "path to the private key (base64)")
	publicKey := flag.String("public", "", "expected public key (base64)")
	manifestPath := flag.String("manifest", "", "update.json to sign")
	flag.Parse()
	if *verify {
		raw, err := os.ReadFile(*manifestPath)
		if err != nil {
			fatal(err)
		}
		var m manifest
		if err := json.Unmarshal(raw, &m); err != nil {
			fatal(err)
		}
		pub, pubErr := base64.StdEncoding.DecodeString(*publicKey)
		sig, sigErr := base64.StdEncoding.DecodeString(m.Signature)
		if pubErr != nil || len(pub) != ed25519.PublicKeySize || sigErr != nil ||
			len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, payload(m), sig) {
			fatal(errors.New("release manifest signature does not match the pinned public key"))
		}
		fmt.Println("Valid signed release manifest")
		return
	}
	if *keyPath == "" {
		fatal(errors.New("-key is required"))
	}
	if *generate {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(*keyPath), 0700); err != nil {
			fatal(err)
		}
		if err := os.WriteFile(*keyPath, []byte(base64.StdEncoding.EncodeToString(priv)), 0600); err != nil {
			fatal(err)
		}
		fmt.Println("Public key (safe to embed):", base64.StdEncoding.EncodeToString(pub))
		return
	}
	if *manifestPath == "" {
		fatal(errors.New("-manifest is required when signing"))
	}
	encoded, err := os.ReadFile(*keyPath)
	if err != nil {
		fatal(err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(key) != ed25519.PrivateKeySize {
		fatal(errors.New("invalid private key"))
	}
	raw, err := os.ReadFile(*manifestPath)
	if err != nil {
		fatal(err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		fatal(err)
	}
	if m.Version == "" || m.URL == "" || len(m.SHA256) != 64 || m.Size <= 0 ||
		m.Channel != "stable" || m.Architecture != "windows-amd64" {
		fatal(errors.New("invalid stable Windows release manifest"))
	}
	m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.PrivateKey(key), payload(m)))
	output, err := json.Marshal(m)
	if err != nil {
		fatal(err)
	}
	temp := *manifestPath + ".signing"
	if err := os.WriteFile(temp, output, 0600); err != nil {
		fatal(err)
	}
	if err := os.Rename(temp, *manifestPath); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
