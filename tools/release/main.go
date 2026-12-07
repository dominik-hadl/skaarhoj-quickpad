// Command release builds the packages to hand to others: a zip for macOS
// with Quickpad.app (for Apple Silicon and Intel) and one for Windows with
// quickpad.exe, each with a short guide.
//
//	go run ./tools/release [-version 1.0] [-out dist]
//
// It needs rcodesign to sign the app, which "mise install" provides.
package main

import (
	"archive/zip"
	"bytes"
	"debug/macho"
	_ "embed"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"
)

//go:embed guide.txt
var guideText string

// guide returns the guide for one system.
func guide(mac bool) ([]byte, error) {
	t, err := template.New("guide").Parse(guideText)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = t.Execute(&out, struct{ Mac bool }{mac})
	return out.Bytes(), err
}

// infoPlist describes the app to macOS. LSUIElement makes it an app without
// a Dock icon, as it lives in the menu bar.
const infoPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>Quickpad</string>
	<key>CFBundleDisplayName</key>
	<string>Quickpad</string>
	<key>CFBundleIdentifier</key>
	<string>com.github.dominik-hadl.quickpad</string>
	<key>CFBundleExecutable</key>
	<string>Quickpad</string>
	<key>CFBundleIconFile</key>
	<string>Quickpad</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleShortVersionString</key>
	<string>{{.}}</string>
	<key>CFBundleVersion</key>
	<string>{{.}}</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSLocalNetworkUsageDescription</key>
	<string>Quickpad connects to your SKAARHOJ Quick Pad on the local network.</string>
</dict>
</plist>
`

type file struct {
	name string
	mode os.FileMode
	data []byte
}

func main() {
	version := flag.String("version", "", "version to build (default: from git)")
	out := flag.String("out", "dist", "`folder` for the packages")
	preview := flag.String("icon", "", "only write the app icon to this PNG `file`")
	flag.Parse()
	if *preview != "" {
		var buf bytes.Buffer
		if err := png.Encode(&buf, drawIcon(512)); err != nil {
			fmt.Fprintln(os.Stderr, "release:", err)
			os.Exit(1)
		}
		if err := os.WriteFile(*preview, buf.Bytes(), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "release:", err)
			os.Exit(1)
		}
		return
	}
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

	var plist bytes.Buffer
	if err := template.Must(template.New("plist").Parse(infoPlist)).Execute(&plist, version); err != nil {
		return err
	}
	icon, err := icns()
	if err != nil {
		return err
	}
	macGuide, err := guide(true)
	if err != nil {
		return err
	}
	windowsGuide, err := guide(false)
	if err != nil {
		return err
	}

	app, err := signedApp(tmp, []file{
		{"Quickpad.app/Contents/Info.plist", 0o644, plist.Bytes()},
		{"Quickpad.app/Contents/PkgInfo", 0o644, []byte("APPL????")},
		{"Quickpad.app/Contents/MacOS/Quickpad", 0o755, mac},
		{"Quickpad.app/Contents/Resources/Quickpad.icns", 0o644, icon},
	})
	if err != nil {
		return err
	}
	for i := range app {
		app[i].name = "Quickpad/" + app[i].name
	}

	for name, files := range map[string][]file{
		"quickpad-macos.zip": append(app, file{"Quickpad/README.txt", 0o644, macGuide}),
		"quickpad-windows.zip": {
			{"quickpad/quickpad.exe", 0o755, windows},
			{"quickpad/README.txt", 0o644, windowsGuide},
		},
	} {
		file := filepath.Join(out, name)
		if err := writeZip(file, files); err != nil {
			return err
		}
		fmt.Println("Wrote", file)
	}
	fmt.Println("Version", version)
	return nil
}

// signedApp signs the app made of the given files and returns its files,
// which then include the signature.
//
// The signature is "ad hoc": it names no developer, so macOS still warns
// about the app the first time. But without it macOS does not take the
// program for the app its Info.plist describes, and then refuses it the
// local network even when the user has allowed that for the app.
func signedApp(tmp string, files []file) ([]file, error) {
	rcodesign, err := findTool("rcodesign")
	if err != nil {
		return nil, err
	}
	root := filepath.Join(tmp, "app")
	for _, f := range files {
		path := filepath.Join(root, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, f.data, f.mode); err != nil {
			return nil, err
		}
	}
	if out, err := exec.Command(rcodesign, "sign", filepath.Join(root, "Quickpad.app")).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("signing the app: %w\n%s", err, out)
	}

	var signed []file
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(root, path)
		signed = append(signed, file{filepath.ToSlash(name), info.Mode().Perm(), data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sealed := false
	for _, f := range signed {
		sealed = sealed || f.name == "Quickpad.app/Contents/_CodeSignature/CodeResources"
	}
	if !sealed {
		return nil, errors.New("signing the app left no signature in it")
	}
	return signed, nil
}

// findTool finds a tool that mise installs for this project.
func findTool(name string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	if out, err := exec.Command("mise", "which", name).Output(); err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	return "", fmt.Errorf("%s was not found: run \"mise install\" in this folder", name)
}

// writeZip packs files, keeping programs executable on macOS.
func writeZip(name string, files []file) error {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, f := range files {
		header := &zip.FileHeader{Name: f.name, Method: zip.Deflate, Modified: time.Now()}
		header.SetMode(f.mode)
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
	return os.WriteFile(name, buf.Bytes(), 0o644)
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
