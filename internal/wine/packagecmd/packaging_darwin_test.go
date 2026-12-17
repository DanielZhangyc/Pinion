package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestLightweightResources(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	stage := t.TempDir()
	for _, name := range []string{"mygo.json", "go.mod", "go.sum", "internal"} {
		if err := os.Symlink(filepath.Join(root, name), filepath.Join(stage, name)); err != nil {
			t.Fatal(err)
		}
	}
	const descriptor = "runtime/runtime-package.json"
	data, err := os.ReadFile(filepath.Join(root, "resources", descriptor))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(stage, "resources")
	dev := filepath.Join(stage, ".mygo/dev/darwin-arm64/Pinion Dev.app/Contents/Resources")
	write := func(path string, content []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	check := func(mode string, pass bool) {
		t.Helper()
		cmd := exec.Command("bash", filepath.Join(root, "tools/package-macos.sh"), mode)
		cmd.Dir = stage
		if out, err := cmd.CombinedOutput(); (err == nil) != pass {
			t.Fatalf("%s: %s %v", mode, out, err)
		}
	}
	write(filepath.Join(src, descriptor), data)
	write(filepath.Join(dev, descriptor), data)
	check("verify", true)
	check("dev-check", true)
	write(filepath.Join(src, "runtime/finewine-runtime.tar.gz"), nil)
	check("verify", false)
	write(filepath.Join(dev, descriptor), bytes.Replace(data, []byte("dl.xy0v0.top"), []byte("example.org"), 1))
	check("dev-check", false)
	write(filepath.Join(dev, descriptor), data)
	write(filepath.Join(dev, "legacy/runtime.tar.gz"), nil)
	check("dev-check", false)
}
