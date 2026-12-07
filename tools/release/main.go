// Command release builds the packages to hand to others: a zip for macOS
// (one program for Apple Silicon and Intel) and one for Windows, each with
// the program and a short guide.
//
//	go run ./tools/release [-version 1.0] [-out dist]
package main

import (
	"archive/zip"
	"bytes"
	"debug/macho"
	_ "embed"
	"encoding/binary"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed README.txt
var guide []byte

func main() {
	version := flag.String("version", "", "version to build (default: from git)")
	out := flag.String("out", "dist", "`folder` for the packages")
	flag.Parse()
	if *version == "" {
		*version = gitVersion()
	}
	if err := release(*version, *out); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

func gitVersion() string {
	out, err := exec.Command("git", "describe", "--tags", "--always", "--dirty").Output()
	if err != nil {
		return "dev"
	}
	return strings.TrimSpace(string(out))
}

func release(version, out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "quickpad-release")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	build := func(goos, goarch string) ([]byte, error) {
		file := filepath.Join(tmp, goos+"-"+goarch)
		cmd := exec.Command("go", "build", "-trimpath",
			"-ldflags", "-s -w -X main.version="+version, "-o", file, "./cmd/quickpad")
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("build for %s/%s: %w", goos, goarch, err)
		}
		return os.ReadFile(file)
	}

	intel, err := build("darwin", "amd64")
	if err != nil {
		return err
	}
	arm, err := build("darwin", "arm64")
	if err != nil {
		return err
	}
	mac, err := universal(intel, arm)
	if err != nil {
		return err
	}
	windows, err := build("windows", "amd64")
	if err != nil {
		return err
	}

	for name, program := range map[string]struct {
		name string
		data []byte
	}{
		"quickpad-macos.zip":   {"quickpad", mac},
		"quickpad-windows.zip": {"quickpad.exe", windows},
	} {
		file := filepath.Join(out, name)
		if err := writeZip(file, program.name, program.data); err != nil {
			return err
		}
		fmt.Println("Wrote", file)
	}
	fmt.Println("Version", version)
	return nil
}

// writeZip packs the program and the guide into a folder "quickpad".
func writeZip(file, programName string, program []byte) error {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range []struct {
		name string
		mode os.FileMode
		data []byte
	}{
		{"quickpad/" + programName, 0o755, program},
		{"quickpad/README.txt", 0o644, guide},
	} {
		header := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: time.Now()}
		header.SetMode(f.mode) // keeps the program executable on macOS
		w, err := z.CreateHeader(header)
		if err != nil {
			return err
		}
		if _, err := w.Write(f.data); err != nil {
			return err
		}
	}
	if err := z.Close(); err != nil {
		return err
	}
	return os.WriteFile(file, buf.Bytes(), 0o644)
}

// universal joins macOS programs for several processors into one that runs
// on all of them, as Apple's lipo does: a table of the programs, followed by
// the programs themselves, each at a multiple of its page size.
func universal(programs ...[]byte) ([]byte, error) {
	const (
		headerSize = 8
		entrySize  = 20
		pageBits   = 14 // 16 KiB, the larger of the page sizes
	)
	type entry struct{ cpu, sub, offset, size, align uint32 }
	entries := make([]entry, len(programs))
	offset := uint32(headerSize + entrySize*len(programs))
	for i, p := range programs {
		f, err := macho.NewFile(bytes.NewReader(p))
		if err != nil {
			return nil, fmt.Errorf("not a macOS program: %w", err)
		}
		offset = (offset + 1<<pageBits - 1) &^ (1<<pageBits - 1)
		entries[i] = entry{uint32(f.Cpu), f.SubCpu, offset, uint32(len(p)), pageBits}
		offset += uint32(len(p))
	}

	out := make([]byte, offset)
	binary.BigEndian.PutUint32(out[0:], macho.MagicFat)
	binary.BigEndian.PutUint32(out[4:], uint32(len(programs)))
	for i, e := range entries {
		at := headerSize + entrySize*i
		for j, v := range []uint32{e.cpu, e.sub, e.offset, e.size, e.align} {
			binary.BigEndian.PutUint32(out[at+4*j:], v)
		}
		copy(out[e.offset:], programs[i])
	}

	// Read it back the way macOS would.
	fat, err := macho.NewFatFile(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("the universal program came out wrong: %w", err)
	}
	if len(fat.Arches) != len(programs) {
		return nil, fmt.Errorf("the universal program holds %d programs, want %d", len(fat.Arches), len(programs))
	}
	return out, nil
}
