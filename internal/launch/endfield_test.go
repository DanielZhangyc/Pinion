package launch

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"os"
	"slices"
	"sync"
	"testing"
	"unicode/utf16"
)

func TestEndfieldBootstrapArgs(t *testing.T) {
	const parent = `C:\Program Files\Hypergryph Launcher\1.0\Games.exe`
	screen := []string{"-screen-fullscreen", "0", "-screen-width", "1280", "-screen-height", "720"}
	for _, arg := range []string{"-force-d3d11", "-force-vulkan"} {
		for _, extra := range [][]string{nil, screen} {
			got, err := endfieldBootstrapArgs(parent, arg, extra)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{parent, `C:\GryphEndfield\Endfield.exe`, `C:\GryphEndfield`, arg}
			if !slices.Equal(got, append(want, extra...)) {
				t.Errorf("args = %q, want %q followed by %q", got, want, extra)
			}
		}
	}
	for _, arg := range []string{"", "-force-metal", "-force-d3d12", "-force-d3d11 -extra", "-force-vulkan ", "-FORCE-VULKAN", "-screen-fullscreen"} {
		if _, err := endfieldBootstrapArgs(parent, arg, screen); err == nil {
			t.Errorf("accepted invalid graphics argument %q", arg)
		}
	}
	if _, err := endfieldBootstrapArgs("", "-force-d3d11", nil); err == nil {
		t.Error("accepted empty parent")
	}
}

func TestEmbeddedBootstrapBinary(t *testing.T) {
	if bootstrapVersion != "3" {
		t.Errorf("bootstrap version = %q, want 3", bootstrapVersion)
	}
	file, err := pe.NewFile(bytes.NewReader(endfieldBootstrap))
	if err != nil {
		t.Fatal(err)
	}
	if file.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		t.Errorf("bootstrap machine = %#x, want amd64", file.Machine)
	}
	for _, arg := range []string{"-force-d3d11", "-force-vulkan", "-screen-fullscreen"} {
		encoded, err := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(arg+"\x00")))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(endfieldBootstrap, encoded) {
			t.Errorf("bootstrap missing UTF-16LE %q", arg)
		}
	}
}

func TestEmbeddedBootstrapDeployment(t *testing.T) {
	root := t.TempDir()
	path, err := deployEndfieldBootstrap(root)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	again, err := deployEndfieldBootstrap(root)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(again)
	if err != nil {
		t.Fatal(err)
	}
	if path != again || !os.SameFile(before, after) {
		t.Fatal("redeploying the same embedded helper replaced its file")
	}
	if err := os.Truncate(path, before.Size()-1); err != nil {
		t.Fatal(err)
	}
	if _, err := deployEndfieldBootstrap(root); err == nil {
		t.Fatal("a damaged deployed helper was accepted")
	}
	damaged, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if damaged.Size() != before.Size()-1 || !os.SameFile(before, damaged) {
		t.Fatal("deployment overwrote the existing damaged helper")
	}
}

func TestConcurrentBootstrapDeployment(t *testing.T) {
	root := t.TempDir()
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			path, err := deployEndfieldBootstrap(root)
			if err != nil {
				t.Error(err)
				return
			}
			if err := verifyEndfieldBootstrap(path); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
}
