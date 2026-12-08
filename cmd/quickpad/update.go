package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/update"
)

// updateAPI is GitHub's address, "" for the real one.
var updateAPI = ""

func updateClient() update.Client {
	return update.Client{API: updateAPI, Program: "quickpad/" + version}
}

// isRelease says whether this program is a version that was released, and so
// can be out of date.
func isRelease() bool { return update.Newer("0", version) || version == "0" }

// appBundle returns the macOS app that the program at exe is in, or "" if it
// is in none.
func appBundle(exe string) string {
	if i := strings.Index(exe, ".app/Contents/MacOS/"); i >= 0 {
		return exe[:i+len(".app")]
	}
	return ""
}

// replaceable says why the app that the program at exe is in cannot be
// replaced by a newer one, or nil if it can be tried.
func replaceable(exe string) error {
	switch {
	case appBundle(exe) == "":
		return errors.New("this program is not inside the Quickpad app")
	case strings.Contains(exe, "/AppTranslocation/"):
		return errors.New("macOS is running Quickpad from a temporary place. Move it to the Applications folder and open it from there")
	}
	return nil
}

// installUpdate downloads the macOS package of a release and puts its app in
// the place of the app at appPath.
func installUpdate(ctx context.Context, r update.Release, appPath string) error {
	asset, ok := r.Asset(update.MacPackage)
	if !ok {
		return fmt.Errorf("version %s has no package for the Mac (%s)", r.Version, update.MacPackage)
	}
	dir, err := os.MkdirTemp("", "quickpad-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	file, err := updateClient().Download(ctx, asset, dir)
	if err != nil {
		return fmt.Errorf("the download failed: %w", err)
	}
	return update.InstallApp(file, appPath)
}

// updateOffer is the question whether to install a newer version: its
// message and its explanation.
func updateOffer(r update.Release) (message, detail string) {
	notes := r.Notes
	const most = 700
	if len(notes) > most {
		notes = strings.TrimSpace(notes[:strings.LastIndexAny(notes[:most], " \n")]) + " …"
	}
	detail = "You have " + appName + " " + version + "."
	if notes != "" {
		detail += "\n\n" + notes
	}
	return appName + " " + r.Version + " is available", detail
}

// updateProblem says in a sentence why the newest version is not known.
func updateProblem(err error) string {
	if errors.Is(err, update.ErrNoRelease) {
		return "No released version was found at github.com/" + update.Repo + "."
	}
	return "GitHub could not be asked for the newest version: " + err.Error()
}

// updateCommand looks for a newer version and, inside the macOS app, can
// install it.
func updateCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("update", flag.ExitOnError)
	install := fs.Bool("install", false, "install the newer version in place of the app this program is in")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return errors.New("update takes no arguments, only options")
	}
	r, err := updateClient().Latest(ctx)
	if err != nil {
		return errors.New(updateProblem(err))
	}
	switch {
	case !isRelease():
		fmt.Printf("This quickpad (%s) is not a released version. The newest release is %s:\n  %s\n", version, r.Version, r.Page)
		return nil
	case !update.Newer(version, r.Version):
		fmt.Printf("quickpad %s is the newest version.\n", version)
		return nil
	}
	fmt.Printf("quickpad %s is available; this is %s.\n", r.Version, version)
	if r.Notes != "" {
		fmt.Printf("\n%s\n\n", r.Notes)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if !*install {
		if replaceable(exe) == nil {
			fmt.Println("To install it:  " + exe + " update -install")
		}
		fmt.Println("Download: " + r.Page)
		return nil
	}
	if err := replaceable(exe); err != nil {
		return fmt.Errorf("%w. Download the new version from %s", err, r.Page)
	}
	fmt.Println("Downloading and installing ...")
	if err := installUpdate(ctx, r, appBundle(exe)); err != nil {
		return err
	}
	fmt.Printf("Installed %s %s. If Quickpad is running, quit it and open it again.\n", appName, r.Version)
	return nil
}
