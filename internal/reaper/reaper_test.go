package reaper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var device = Device{Name: "Quickpad", ReceivePort: 8000, SendHost: "127.0.0.1", SendPort: 9000, Pattern: "Quickpad"}

const deviceLine = `OSC "Quickpad" 3 8000 "127.0.0.1" 9000 1024 10 "Quickpad"`

func TestEdit(t *testing.T) {
	for name, tc := range map[string]struct {
		ini, want string
		says      string // part of what is reported, "" for nothing
	}{
		"no surfaces yet": {
			ini:  "[REAPER]\nvolume=1\n[other]\nx=1\n",
			want: "[REAPER]\ncsurf_cnt=1\ncsurf_0=" + deviceLine + "\nvolume=1\n[other]\nx=1\n",
			says: "Added",
		},
		"after other surfaces": {
			ini:  "[other]\nx=1\n[reaper]\na=1\ncsurf_cnt=1\ncsurf_0=HUI 0 0 0 0\nb=2\n",
			want: "[other]\nx=1\n[reaper]\na=1\ncsurf_cnt=2\ncsurf_0=HUI 0 0 0 0\ncsurf_1=" + deviceLine + "\nb=2\n",
			says: "Added",
		},
		"already there": {
			ini:  "[REAPER]\ncsurf_cnt=1\ncsurf_0=" + deviceLine + "\n",
			want: "[REAPER]\ncsurf_cnt=1\ncsurf_0=" + deviceLine + "\n",
		},
		"same name, other ports": {
			ini:  "[REAPER]\ncsurf_cnt=2\ncsurf_0=OSC \"Quickpad\" 3 8100 \"10.0.0.2\" 9100 1024 10 \"\"\ncsurf_1=HUI 0 0 0 0\n",
			want: "[REAPER]\ncsurf_cnt=2\ncsurf_0=" + deviceLine + "\ncsurf_1=HUI 0 0 0 0\n",
			says: "Updated",
		},
		"set up by hand before": {
			ini:  "[REAPER]\ncsurf_cnt=1\ncsurf_0=OSC \"My pad\" 3 8000 \"127.0.0.1\" 9000 1024 10 \"\"\n",
			want: "[REAPER]\ncsurf_cnt=1\ncsurf_0=" + deviceLine + "\n",
			says: `Replaced the OSC device "My pad"`,
		},
		"another device on the port": {
			ini:  "[REAPER]\ncsurf_cnt=1\ncsurf_0=OSC \"Phone\" 3 8000 \"10.0.0.7\" 9001 1024 10 \"\"\n",
			want: "[REAPER]\ncsurf_cnt=2\ncsurf_0=OSC \"Phone\" 3 8000 \"10.0.0.7\" 9001 1024 10 \"\"\ncsurf_1=" + deviceLine + "\n",
			says: `"Phone" also listens on port 8000`,
		},
		"leftover beyond the count": {
			ini:  "[REAPER]\ncsurf_cnt=0\ncsurf_0=HUI 0 0 0 0\n",
			want: "[REAPER]\ncsurf_cnt=1\ncsurf_0=" + deviceLine + "\n",
			says: "Added",
		},
		"windows line ends, no last one": {
			ini:  "[reaper]\r\ncsurf_cnt=0\r\n[x]\r\ny=1",
			want: "[reaper]\r\ncsurf_cnt=1\r\ncsurf_0=" + deviceLine + "\r\n[x]\r\ny=1",
			says: "Added",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, done, err := edit([]byte(tc.ini), device)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got\n%q\nwant\n%q", got, tc.want)
			}
			said := strings.Join(done, " ")
			if (tc.says == "") != (said == "") || !strings.Contains(said, tc.says) {
				t.Errorf("reported %q, want %q", said, tc.says)
			}
			// Doing it again changes nothing.
			again, _, err := edit(got, device)
			if err != nil || string(again) != string(got) {
				t.Errorf("a second edit changed the file: %q (%v)", again, err)
			}
		})
	}
}

func TestEditRefusesOtherFiles(t *testing.T) {
	if _, _, err := edit([]byte("[something]\nx=1\n"), device); err == nil {
		t.Error("no error for a file without a [REAPER] section")
	}
}

func TestInstall(t *testing.T) {
	dir := t.TempDir()
	pattern := []byte("PLAY t/play\n")

	if _, err := Installed(dir, device, pattern); err != ErrNoSettings {
		t.Fatalf("Installed without reaper.ini: %v, want ErrNoSettings", err)
	}
	if _, err := Install(dir, device, pattern); err == nil {
		t.Fatal("Install without reaper.ini: no error")
	}

	original := "[REAPER]\ncsurf_cnt=1\ncsurf_0=HUI 0 0 0 0\n"
	ini := filepath.Join(dir, "reaper.ini")
	if err := os.WriteFile(ini, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := Installed(dir, device, pattern); ok || err != nil {
		t.Fatalf("Installed before Install = %v, %v", ok, err)
	}
	if status, _ := Check(dir, device, pattern); status != NotSetUp {
		t.Errorf("Check before Install = %v, want NotSetUp", status)
	}

	done, err := Install(dir, device, pattern)
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 3 {
		t.Errorf("reported %q, want the device, the pattern file and the backup", done)
	}
	if ok, err := Installed(dir, device, pattern); !ok || err != nil {
		t.Fatalf("Installed after Install = %v, %v", ok, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "OSC", "Quickpad.ReaperOSC")); string(got) != string(pattern) {
		t.Errorf("pattern file = %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, backupName)); string(got) != original {
		t.Errorf("backup = %q, want the original settings", got)
	}
	if info, _ := os.Stat(ini); info.Mode().Perm() != 0o600 {
		t.Errorf("reaper.ini mode = %v, want it kept", info.Mode().Perm())
	}

	// Nothing to do the second time; a changed pattern file is replaced, and
	// the backup stays the first one.
	if done, err := Install(dir, device, pattern); err != nil || len(done) != 0 {
		t.Errorf("second Install = %q, %v", done, err)
	}
	if status, _ := Check(dir, device, pattern); status != SetUp {
		t.Errorf("Check after Install = %v, want SetUp", status)
	}
	if ok, _ := Installed(dir, device, []byte("STOP t/stop\n")); ok {
		t.Error("Installed with another pattern file = true")
	}
	// A newer version of the program brings another pattern file, or the
	// ports were changed: that is an update, not a first setup.
	if status, _ := Check(dir, device, []byte("STOP t/stop\n")); status != Outdated {
		t.Errorf("Check with another pattern file = %v, want Outdated", status)
	}
	moved := device
	moved.SendPort++
	if status, _ := Check(dir, moved, pattern); status != Outdated {
		t.Errorf("Check with another port = %v, want Outdated", status)
	}
	if done, err := Install(dir, device, []byte("STOP t/stop\n")); err != nil || len(done) != 1 {
		t.Errorf("Install of a new pattern file = %q, %v", done, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, backupName)); string(got) != original {
		t.Errorf("backup = %q, want the original settings", got)
	}
}
