package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestKeygenExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seed")
	var out bytes.Buffer
	if err := keygen(path, &out); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 || info.Size() != ed25519.SeedSize {
		t.Fatal("invalid seed permissions or length")
	}
	seed, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	public := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if out.String() != base64.StdEncoding.EncodeToString(public)+"\n" {
		t.Fatal("expected only the public key")
	}
	out.Reset()
	if keygen(path, &out) == nil || out.Len() != 0 {
		t.Fatal("existing seed must not be overwritten")
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, seed) {
		t.Fatal("seed changed")
	}
}
