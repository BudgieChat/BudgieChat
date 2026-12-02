// Command release-sign makes the release key and signs SHA256SUMS files.
// budgie upgrade installs a binary only when its SHA256SUMS carries this signature.
//
// Only the maintainer who cuts releases runs this. People installing budgie never
// need it or any key: the public key is baked into cmd/chat/upgrade.go.
//
//	go run ./cmd/release-sign -keygen release.key
//	go run ./cmd/release-sign -key release.key dist/SHA256SUMS dist/pro/SHA256SUMS
//
// The key file never goes into git or onto a server; keep it offline. It is not
// the license key: whoever has it can make every server install their binary.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	keygen := flag.String("keygen", "", "write a new release key to this file and print its public key")
	keyFile := flag.String("key", "", "the release key file")
	flag.Parse()

	if *keygen != "" {
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return err
		}
		// O_EXCL: a typo must not overwrite the key every server trusts
		f, err := os.OpenFile(*keygen, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(f, base64.StdEncoding.EncodeToString(key.Seed())); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(pub))
		return nil
	}

	if *keyFile == "" || flag.NArg() == 0 {
		return errors.New("usage: release-sign -keygen <file>, or release-sign -key <file> <SHA256SUMS>...")
	}
	b, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the key file is not a release key")
	}
	key := ed25519.NewKeyFromSeed(seed)
	for _, name := range flag.Args() {
		sums, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, sums))
		if err := os.WriteFile(name+".sig", []byte(sig+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}
