// Package update finds newer versions of the program among the releases of
// its repository on GitHub, and installs one in place of the macOS app.
package update

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Repo is where the releases are.
const Repo = "dominik-hadl/skaarhoj-quickpad"

// The packages of a release, as tools/release names them.
const (
	MacPackage     = "quickpad-macos.zip"
	WindowsPackage = "quickpad-windows.zip"
)

// maxPackage is more than a package will ever be.
const maxPackage = 200 << 20

// Release is a version that can be downloaded.
type Release struct {
	Version string // such as 0.7.0
	Page    string // its page for people
	Notes   string // what is new, as its author wrote it
	Assets  []Asset
}

// Asset is a file of a release.
type Asset struct {
	Name string
	URL  string
	Size int64
	// SHA256 is the checksum of the file as GitHub has it, in hex, or "".
	SHA256 string
}

// Asset returns the file of that name.
func (r Release) Asset(name string) (Asset, bool) {
	for _, a := range r.Assets {
		if a.Name == name {
			return a, true
		}
	}
	return Asset{}, false
}

// ErrNoRelease means that the repository has no release (that the public
// can see).
var ErrNoRelease = errors.New("no release was found")

// Client asks GitHub.
type Client struct {
	// API is GitHub's address, https://api.github.com if "".
	API string
	// Program names this program to GitHub, with its version.
	Program string
	HTTP    *http.Client
}

func (c Client) get(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	if c.Program != "" {
		req.Header.Set("User-Agent", c.Program)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}

// Latest returns the newest release.
func (c Client) Latest(ctx context.Context) (Release, error) {
	api := c.API
	if api == "" {
		api = "https://api.github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := c.get(ctx, api+"/repos/"+Repo+"/releases/latest", "application/vnd.github+json")
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return Release{}, ErrNoRelease
	case resp.StatusCode != http.StatusOK:
		return Release{}, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var found struct {
		Tag    string `json:"tag_name"`
		Page   string `json:"html_url"`
		Notes  string `json:"body"`
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Size   int64  `json:"size"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&found); err != nil {
		return Release{}, fmt.Errorf("GitHub's answer was not understood: %w", err)
	}
	r := Release{Version: strings.TrimPrefix(found.Tag, "v"), Page: found.Page, Notes: strings.TrimSpace(found.Notes)}
	if _, ok := parse(r.Version); !ok {
		return Release{}, fmt.Errorf("the newest release is called %q, which is not a version", found.Tag)
	}
	for _, a := range found.Assets {
		sum, _ := strings.CutPrefix(a.Digest, "sha256:")
		if !strings.HasPrefix(a.Digest, "sha256:") {
			sum = ""
		}
		r.Assets = append(r.Assets, Asset{Name: a.Name, URL: a.URL, Size: a.Size, SHA256: sum})
	}
	return r, nil
}

// parse reads a version such as 0.7.0 or 1.2.
func parse(version string) ([]int, bool) {
	var out []int
	for _, part := range strings.Split(version, ".") {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, len(out) > 0
}

// Newer says whether a version is newer than the one in use. A version in
// use that is not a number, as of a build that is not a release, is never
// out of date.
func Newer(inUse, other string) bool {
	a, ok := parse(strings.TrimPrefix(inUse, "v"))
	b, ok2 := parse(strings.TrimPrefix(other, "v"))
	if !ok || !ok2 {
		return false
	}
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return y > x
		}
	}
	return false
}

// Download fetches a file of a release into a folder and returns where it
// is. The file is checked against the size and the checksum that GitHub
// gave for it.
func (c Client) Download(ctx context.Context, a Asset, dir string) (string, error) {
	if a.Size <= 0 || a.Size > maxPackage {
		return "", fmt.Errorf("%s: an unlikely size (%d bytes)", a.Name, a.Size)
	}
	resp, err := c.get(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: GitHub answered %s", a.Name, resp.Status)
	}
	file := filepath.Join(dir, filepath.Base(a.Name))
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(resp.Body, a.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
	case n != a.Size:
		err = fmt.Errorf("%s: got %d bytes, not the %d that it has", a.Name, n, a.Size)
	case a.SHA256 != "" && !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), a.SHA256):
		err = fmt.Errorf("%s: what arrived is not what GitHub has (the checksums differ)", a.Name)
	}
	if err != nil {
		os.Remove(file)
		return "", err
	}
	return file, nil
}

// ErrNotWritable means that the app cannot be replaced where it is.
var ErrNotWritable = errors.New("the folder of the app cannot be written to")

// InstallApp puts the app from a package (a zip file with a .app in it) in
// the place of the app at appPath. The app that was there is only removed
// when the new one is in place.
func InstallApp(zipFile, appPath string) error {
	appPath = filepath.Clean(appPath)
	if !strings.HasSuffix(appPath, ".app") {
		return fmt.Errorf("%s is not an app", appPath)
	}
	archive, err := zip.OpenReader(zipFile)
	if err != nil {
		return err
	}
	defer archive.Close()

	// A place next to the app, so that swapping is one step each.
	work, err := os.MkdirTemp(filepath.Dir(appPath), ".quickpad-update-")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("%w: %s", ErrNotWritable, filepath.Dir(appPath))
		}
		return err
	}
	defer os.RemoveAll(work)

	fresh := filepath.Join(work, "new.app")
	if err := unpackApp(&archive.Reader, filepath.Base(appPath), fresh); err != nil {
		return err
	}
	program := filepath.Join(fresh, "Contents", "MacOS", strings.TrimSuffix(filepath.Base(appPath), ".app"))
	if info, err := os.Stat(program); err != nil || info.Mode()&0o100 == 0 {
		return errors.New("the package has no program in it that can be started")
	}

	old := filepath.Join(work, "old.app")
	hadOld := true
	if err := os.Rename(appPath, old); errors.Is(err, os.ErrNotExist) {
		hadOld = false
	} else if err != nil {
		return fmt.Errorf("the app in use cannot be moved away: %w", err)
	}
	if err := os.Rename(fresh, appPath); err != nil {
		if hadOld {
			os.Rename(old, appPath)
		}
		return fmt.Errorf("the new app cannot be put in place: %w", err)
	}
	return nil
}

// unpackApp writes the app of that name in an archive to dst.
func unpackApp(archive *zip.Reader, name, dst string) error {
	found := false
	for _, f := range archive.File {
		if !filepath.IsLocal(filepath.FromSlash(strings.TrimSuffix(f.Name, "/"))) {
			return fmt.Errorf("the package has a file that leads out of it: %s", f.Name)
		}
		// Its files are those below the first folder called like the app.
		clean := path.Clean(f.Name)
		at := strings.Index("/"+clean+"/", "/"+name+"/")
		if at < 0 {
			continue
		}
		rel := strings.TrimPrefix(clean[at:], name)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return fmt.Errorf("the package has a file outside the app: %s", f.Name)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		case !mode.IsRegular():
			return fmt.Errorf("the package has something that is not a file: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		perm := os.FileMode(0o644)
		if mode&0o111 != 0 {
			perm = 0o755
		}
		if err := unpackFile(f, target, perm); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return fmt.Errorf("the package has no %s in it", name)
	}
	return nil
}

func unpackFile(f *zip.File, target string, perm os.FileMode) error {
	if f.UncompressedSize64 > maxPackage {
		return fmt.Errorf("%s: an unlikely size", f.Name)
	}
	src, err := f.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, io.LimitReader(src, maxPackage)); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}
