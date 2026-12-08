// Package reaper prepares REAPER for the panel: it adds an OSC control
// surface to REAPER's settings and installs the pattern file that goes with
// it, which is what Preferences > Control/OSC/web does by hand.
package reaper

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Device is an OSC control surface as REAPER knows it.
type Device struct {
	// Name is shown in REAPER's list of control surfaces.
	Name string
	// ReceivePort is the port REAPER listens on.
	ReceivePort int
	// SendHost and SendPort are where REAPER sends its feedback.
	SendHost string
	SendPort int
	// Pattern is the name of the pattern file, without ".ReaperOSC".
	Pattern string
}

// ErrNoSettings means that there is no reaper.ini: REAPER is not installed
// for this user, or has never been started.
var ErrNoSettings = errors.New("REAPER's settings were not found")

const (
	// REAPER's own defaults for an OSC device.
	maxPacketSize = 1024
	sendSleep     = 10
	// Receive from the device and send to it.
	flagsReceiveAndSend = 3

	backupName = "reaper.ini.before-quickpad"
)

// value is the device as REAPER writes it into reaper.ini.
func (d Device) value() string {
	return fmt.Sprintf(`OSC "%s" %d %d "%s" %d %d %d "%s"`,
		d.Name, flagsReceiveAndSend, d.ReceivePort, d.SendHost, d.SendPort, maxPacketSize, sendSleep, d.Pattern)
}

// ResourceDir is where REAPER keeps its settings for the current user.
func ResourceDir() (string, error) {
	switch runtime.GOOS {
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "REAPER"), nil
	case "windows":
		appData := os.Getenv("APPDATA")
		if appData == "" {
			return "", errors.New("APPDATA is not set")
		}
		return filepath.Join(appData, "REAPER"), nil
	default:
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "REAPER"), nil
	}
}

// Running reports whether REAPER is running. REAPER writes its settings when
// it quits, so a change made while it runs would be lost.
func Running() bool {
	switch runtime.GOOS {
	case "windows":
		out, err := exec.Command("tasklist", "/FI", "IMAGENAME eq reaper.exe", "/FO", "CSV", "/NH").Output()
		return err == nil && bytes.Contains(bytes.ToLower(out), []byte("reaper.exe"))
	case "darwin":
		return exec.Command("pgrep", "-x", "REAPER").Run() == nil
	default:
		return exec.Command("pgrep", "-x", "reaper").Run() == nil
	}
}

// Status is how far REAPER is set up for a device.
type Status int

const (
	// NotSetUp: REAPER does not know the device.
	NotSetUp Status = iota
	// Outdated: REAPER knows a device of that name, but not as it should be
	// now. It was set up for another version of the program, which had
	// another pattern file, or for other ports.
	Outdated
	// SetUp: REAPER has exactly this device and pattern file.
	SetUp
)

// Check reports how far REAPER in dir is set up with this device and pattern
// file.
func Check(dir string, d Device, pattern []byte) (Status, error) {
	ini, err := os.ReadFile(filepath.Join(dir, "reaper.ini"))
	if errors.Is(err, os.ErrNotExist) {
		return NotSetUp, ErrNoSettings
	}
	if err != nil {
		return NotSetUp, err
	}
	edited, _, err := edit(ini, d)
	if err != nil {
		return NotSetUp, err
	}
	have, err := os.ReadFile(patternFile(dir, d))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return NotSetUp, err
	}
	switch {
	case bytes.Equal(edited, ini) && err == nil && bytes.Equal(have, pattern):
		return SetUp, nil
	case hasDevice(ini, d.Name):
		return Outdated, nil
	}
	return NotSetUp, nil
}

// Installed reports whether REAPER in dir is set up with exactly this device
// and pattern file.
func Installed(dir string, d Device, pattern []byte) (bool, error) {
	status, err := Check(dir, d, pattern)
	return status == SetUp, err
}

// hasDevice reports whether reaper.ini lists an OSC device of that name.
func hasDevice(ini []byte, name string) bool {
	for _, line := range strings.Split(string(ini), "\n") {
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "=")
		if !ok || !strings.HasPrefix(key, "csurf_") {
			continue
		}
		if d, ok := parseOSC(value); ok && d.Name == name {
			return true
		}
	}
	return false
}

// Install sets up REAPER in dir with the device and its pattern file. It
// returns what it did, in sentences for the user. REAPER must not be running.
func Install(dir string, d Device, pattern []byte) ([]string, error) {
	iniFile := filepath.Join(dir, "reaper.ini")
	ini, err := os.ReadFile(iniFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w in %s: start REAPER once, quit it, and try again", ErrNoSettings, dir)
	}
	if err != nil {
		return nil, err
	}
	edited, done, err := edit(ini, d)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", iniFile, err)
	}

	file := patternFile(dir, d)
	if have, err := os.ReadFile(file); err != nil || !bytes.Equal(have, pattern) {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(file, pattern, 0o644); err != nil {
			return nil, err
		}
		done = append(done, "Wrote "+file+".")
	}

	if !bytes.Equal(edited, ini) {
		// Keep the settings as they were before the first change.
		backup := filepath.Join(dir, backupName)
		if _, err := os.Stat(backup); errors.Is(err, os.ErrNotExist) {
			if err := os.WriteFile(backup, ini, 0o644); err != nil {
				return nil, err
			}
			done = append(done, "Kept the settings as they were in "+backup+".")
		}
		if err := replaceFile(iniFile, edited); err != nil {
			return nil, err
		}
	}
	return done, nil
}

func patternFile(dir string, d Device) string {
	return filepath.Join(dir, "OSC", d.Pattern+".ReaperOSC")
}

// replaceFile writes a file in one step, so that it is never half written.
func replaceFile(file string, data []byte) error {
	mode := os.FileMode(0o644)
	if info, err := os.Stat(file); err == nil {
		mode = info.Mode().Perm()
	}
	tmp := file + ".quickpad-tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// edit returns reaper.ini with the device in its list of control surfaces,
// and what was changed, in sentences for the user. REAPER keeps the list in
// its [REAPER] section as
//
//	csurf_cnt=2
//	csurf_0=OSC "name" flags receiveport "sendhost" sendport maxpacket sleep "pattern"
//	csurf_1=...
//
// A device of the same name is replaced, and so is an OSC device that uses
// the same two ports: that is this device, set up by hand earlier.
func edit(ini []byte, d Device) ([]byte, []string, error) {
	eol := "\n"
	if bytes.Contains(ini, []byte("\r\n")) {
		eol = "\r\n"
	}
	text := string(ini)
	endsWithEOL := strings.HasSuffix(text, "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}

	// The [REAPER] section: from the line after its header to end.
	start, end := -1, len(lines)
	for i, line := range lines {
		line = strings.TrimSpace(line)
		switch {
		case start < 0 && strings.EqualFold(line, "[reaper]"):
			start = i + 1
		case start >= 0 && strings.HasPrefix(line, "["):
			end = i
		}
		if end != len(lines) {
			break
		}
	}
	if start < 0 {
		return nil, nil, errors.New("this is not a REAPER settings file: it has no [REAPER] section")
	}

	count, countLine := 0, -1
	surfaces := map[int]int{} // number of the surface -> its line
	lastLine := start - 1     // where to add lines after
	for i := start; i < end; i++ {
		key, value, ok := strings.Cut(lines[i], "=")
		if !ok || !strings.HasPrefix(key, "csurf_") {
			continue
		}
		if key == "csurf_cnt" {
			count, _ = strconv.Atoi(strings.TrimSpace(value))
			countLine, lastLine = i, i
		} else if n, err := strconv.Atoi(strings.TrimPrefix(key, "csurf_")); err == nil {
			surfaces[n], lastLine = i, i
		}
	}

	var done []string
	slot, clash, replaced := -1, "", false
	for n := 0; n < count; n++ {
		i, ok := surfaces[n]
		if !ok {
			continue
		}
		_, value, _ := strings.Cut(lines[i], "=")
		other, ok := parseOSC(value)
		if !ok {
			continue
		}
		samePorts := other.ReceivePort == d.ReceivePort && other.SendPort == d.SendPort
		switch {
		case other.Name == d.Name || samePorts:
			if slot < 0 {
				slot = n
				if other.Name != d.Name {
					replaced = true
					done = append(done, fmt.Sprintf("Replaced the OSC device %q, which used the same ports.", other.Name))
				}
			}
		case other.ReceivePort == d.ReceivePort:
			clash = other.Name
		}
	}
	if clash != "" {
		done = append(done, fmt.Sprintf("Note: the OSC device %q also listens on port %d. Remove it or change its port in REAPER's Preferences > Control/OSC/web.", clash, d.ReceivePort))
	}

	line := func(n int) string { return fmt.Sprintf("csurf_%d=%s", n, d.value()) }
	switch {
	case slot >= 0:
		changed := lines[surfaces[slot]] != line(slot)
		lines[surfaces[slot]] = line(slot)
		if changed && !replaced {
			done = append(done, fmt.Sprintf("Updated the OSC device %q in REAPER's settings.", d.Name))
		}
	default:
		slot = count
		countText := fmt.Sprintf("csurf_cnt=%d", count+1)
		var add []string
		if countLine >= 0 {
			lines[countLine] = countText
		} else {
			add = append(add, countText)
		}
		if i, ok := surfaces[slot]; ok {
			lines[i] = line(slot) // a leftover that REAPER ignored
		} else {
			add = append(add, line(slot))
		}
		lines = append(lines[:lastLine+1], append(add, lines[lastLine+1:]...)...)
		done = append(done, fmt.Sprintf("Added the OSC device %q to REAPER's settings.", d.Name))
	}

	out := strings.Join(lines, eol)
	if endsWithEOL {
		out += eol
	}
	return []byte(out), done, nil
}

// parseOSC reads the value of a csurf line, if it is an OSC device.
func parseOSC(value string) (Device, bool) {
	tokens := split(value)
	if len(tokens) < 6 || tokens[0] != "OSC" {
		return Device{}, false
	}
	d := Device{Name: tokens[1], SendHost: tokens[4]}
	d.ReceivePort, _ = strconv.Atoi(tokens[3])
	d.SendPort, _ = strconv.Atoi(tokens[5])
	if len(tokens) > 8 {
		d.Pattern = tokens[8]
	}
	return d, true
}

// split cuts a line into words, keeping "quoted words" together.
func split(s string) []string {
	var tokens []string
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return tokens
		}
		if s[0] == '"' {
			word, rest, _ := strings.Cut(s[1:], `"`)
			tokens, s = append(tokens, word), rest
			continue
		}
		word, rest, _ := strings.Cut(s, " ")
		tokens, s = append(tokens, word), rest
	}
}
