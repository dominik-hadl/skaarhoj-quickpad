package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, tc := range []struct {
		inUse, other string
		want         bool
	}{
		{"0.7.0", "0.7.1", true},
		{"0.7.0", "0.10.0", true},
		{"0.7.0", "v1.0", true},
		{"0.7", "0.7.0", false},
		{"0.7.0", "0.7.0", false},
		{"0.7.1", "0.7.0", false},
		{"1.0.0", "0.9.9", false},
		{"dev", "9.9.9", false}, // not a release: never out of date
		{"0.7.0", "nightly", false},
		{"0.7.0", "", false},
	} {
		if got := Newer(tc.inUse, tc.other); got != tc.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tc.inUse, tc.other, got, tc.want)
		}
	}
}

// github is a stand-in for GitHub with one release.
func github(t *testing.T, tag string, pkg []byte, digest string) (Client, *httptest.Server) {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	mux.HandleFunc("/repos/"+Repo+"/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		if tag == "" {
			http.NotFound(w, r)
			return
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "quickpad/") {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
		json.NewEncoder(w).Encode(map[string]any{
			"tag_name": tag, "html_url": "https://github.com/" + Repo + "/releases/tag/" + tag, "body": "What is new.\n",
			"assets": []map[string]any{
				{"name": MacPackage, "browser_download_url": server.URL + "/download/" + MacPackage, "size": len(pkg), "digest": digest},
				{"name": "notes.txt", "browser_download_url": server.URL + "/download/notes.txt", "size": 3},
			},
		})
	})
	mux.HandleFunc("/download/"+MacPackage, func(w http.ResponseWriter, r *http.Request) { w.Write(pkg) })
	return Client{API: server.URL, Program: "quickpad/0.7.0"}, server
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

func TestLatestAndDownload(t *testing.T) {
	ctx := context.Background()
	pkg := []byte("this stands in for a package")
	client, _ := github(t, "v0.8.0", pkg, sum(pkg))

	r, err := client.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "0.8.0" || r.Notes != "What is new." || !strings.HasSuffix(r.Page, "/releases/tag/v0.8.0") || len(r.Assets) != 2 {
		t.Fatalf("release = %+v", r)
	}
	asset, ok := r.Asset(MacPackage)
	if !ok || asset.Size != int64(len(pkg)) || asset.SHA256 == "" {
		t.Fatalf("asset = %+v, %v", asset, ok)
	}
	if _, ok := r.Asset(WindowsPackage); ok {
		t.Error("found a package that the release does not have")
	}

	dir := t.TempDir()
	file, err := client.Download(ctx, asset, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, pkg) || filepath.Dir(file) != dir {
		t.Errorf("downloaded %q to %s", got, file)
	}

	// What does not match what GitHub said is not kept.
	for name, change := range map[string]func(*Asset){
		"another checksum": func(a *Asset) { a.SHA256 = strings.Repeat("0", 64) },
		"another size":     func(a *Asset) { a.Size++ },
		"shorter":          func(a *Asset) { a.Size-- },
		"no size":          func(a *Asset) { a.Size = 0 },
	} {
		bad := asset
		change(&bad)
		dir := t.TempDir()
		if _, err := client.Download(ctx, bad, dir); err == nil {
			t.Errorf("%s: downloaded without complaint", name)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: left %d files behind", name, len(left))
		}
	}
}

func TestLatestOddCases(t *testing.T) {
	ctx := context.Background()
	client, _ := github(t, "", nil, "")
	if _, err := client.Latest(ctx); !errors.Is(err, ErrNoRelease) {
		t.Errorf("without a release: %v", err)
	}
	client, _ = github(t, "nightly", nil, "")
	if _, err := client.Latest(ctx); err == nil {
		t.Error("a release that is not a version was taken")
	}
	client, server := github(t, "v1.0.0", nil, "")
	server.Close()
	if _, err := client.Latest(ctx); err == nil {
		t.Error("no error when GitHub cannot be reached")
	}
}

// pack makes a package as tools/release does.
func pack(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if strings.Contains(name, "/MacOS/") {
			mode = 0o755
		}
		h.SetMode(mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		f.Write([]byte(content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), MacPackage)
	if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func newApp(version string) map[string]string {
	return map[string]string{
		"Quickpad/README.txt":                               "read me",
		"Quickpad/Quickpad.app/Contents/Info.plist":         "<plist>" + version + "</plist>",
		"Quickpad/Quickpad.app/Contents/MacOS/Quickpad":     "program " + version,
		"Quickpad/Quickpad.app/Contents/_CodeSignature/Sig": "signature " + version,
	}
}

func TestInstallApp(t *testing.T) {
	apps := t.TempDir()
	app := filepath.Join(apps, "Quickpad.app")
	read := func(rel string) string {
		b, _ := os.ReadFile(filepath.Join(app, rel))
		return string(b)
	}
	// The first time there is no app yet; then the app is replaced, with
	// nothing of the old one left.
	if err := InstallApp(pack(t, newApp("1")), app); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(app, "Contents", "left-over"), []byte("x"), 0o644)
	if err := InstallApp(pack(t, newApp("2")), app); err != nil {
		t.Fatal(err)
	}
	if read("Contents/MacOS/Quickpad") != "program 2" || read("Contents/Info.plist") != "<plist>2</plist>" || read("Contents/_CodeSignature/Sig") != "signature 2" {
		t.Errorf("the app was not replaced: %q", read("Contents/MacOS/Quickpad"))
	}
	if info, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "Quickpad")); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("the program cannot be started: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(app, "Contents", "left-over")); err == nil {
		t.Error("a file of the old app is still there")
	}
	if left, _ := os.ReadDir(apps); len(left) != 1 {
		t.Errorf("%d things in the folder of the app, want only the app", len(left))
	}

	// A package that is not one leaves the app as it is.
	for name, files := range map[string]map[string]string{
		"no app":           {"Quickpad/README.txt": "read me"},
		"no program":       {"Quickpad/Quickpad.app/Contents/Info.plist": "x"},
		"another app":      {"Other/Other.app/Contents/MacOS/Other": "x"},
		"outside the app":  {"Quickpad.app/../../evil": "x", "Quickpad.app/Contents/MacOS/Quickpad": "x"},
		"program not runs": {"Quickpad/Quickpad.app/Contents/Macos/Quickpad": "x"},
	} {
		if err := InstallApp(pack(t, files), app); err == nil {
			t.Errorf("%s: installed without complaint", name)
		}
		if read("Contents/MacOS/Quickpad") != "program 2" {
			t.Fatalf("%s: the app was damaged", name)
		}
		if left, _ := os.ReadDir(apps); len(left) != 1 {
			t.Errorf("%s: left something behind next to the app", name)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(apps), "evil")); err == nil {
		t.Error("a file was written outside the app")
	}
	if err := InstallApp(filepath.Join(apps, "missing.zip"), app); err == nil {
		t.Error("no error for a package that is not there")
	}
	if err := InstallApp(pack(t, newApp("3")), filepath.Join(apps, "quickpad")); err == nil {
		t.Error("no error for a place that is not an app")
	}
}

func TestInstallAppWhereItCannot(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	apps := t.TempDir()
	app := filepath.Join(apps, "Quickpad.app")
	if err := InstallApp(pack(t, newApp("1")), app); err != nil {
		t.Fatal(err)
	}
	os.Chmod(apps, 0o555)
	defer os.Chmod(apps, 0o755)
	if err := InstallApp(pack(t, newApp("2")), app); !errors.Is(err, ErrNotWritable) {
		t.Errorf("error = %v, want ErrNotWritable", err)
	}
}

// The package that tools/release last built here, if there is one.
func TestInstallRealPackage(t *testing.T) {
	pkg := filepath.Join("..", "..", "dist", MacPackage)
	if _, err := os.Stat(pkg); err != nil {
		t.Skip("no package built")
	}
	app := filepath.Join(t.TempDir(), "Quickpad.app")
	if err := InstallApp(pkg, app); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"Contents/Info.plist", "Contents/MacOS/Quickpad", "Contents/_CodeSignature/CodeResources", "Contents/Resources/Quickpad.icns"} {
		if _, err := os.Stat(filepath.Join(app, rel)); err != nil {
			t.Error(err)
		}
	}
}
