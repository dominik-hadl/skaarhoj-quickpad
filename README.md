# skaarhoj-quickpad

Control of applications from a SKAARHOJ Quick Pad, over SKAARHOJ's Raw Panel
protocol. REAPER is supported out of the box, with a layout for recording
sessions; Resolume Arena and TouchDesigner are next.

## Use

```sh
mise install                        # Go toolchain
go test ./...
go run ./cmd/quickpad               # find the panel, control REAPER
go run ./cmd/quickpad setup         # prepare REAPER (it must not be running)
go run ./cmd/quickpad help          # everything else
```

`quickpad` without a configuration file uses the built-in REAPER profile
(`profiles/reaper.yaml`), and without a panel address it looks for the panel
on the local network. On first use it offers to set up REAPER: it adds an OSC
device "Quickpad" to `reaper.ini` and installs `OSC/Quickpad.ReaperOSC`, which
is what Preferences > Control/OSC/web does by hand. The settings as they were
are kept in `reaper.ini.before-quickpad`.

To change what the controls do: `quickpad profile > quickpad.yaml`, edit, and
run again. `quickpad.yaml` in the current folder or next to the program is
used when there is one. The file documents the format.

On macOS the same program is also a menu bar app: started from inside
`Quickpad.app` (or as `quickpad app`) it has no window, only an icon in the
menu bar whose menu shows the state of the panel and of REAPER, sets up
REAPER, opens the controls file (`~/Library/Application Support/Quickpad/quickpad.yaml`,
reloaded when saved), and starts the app at login. It logs to
`~/Library/Logs/Quickpad.log`. The app talks to AppKit through the
Objective-C runtime without cgo (`purego`), so it is built on any computer,
like everything else here.

Other commands: `find` lists panels, `monitor HOST` shows a panel's controls
and what they report (each display shows its control number), `fakepanel`
runs a fake Quick Pad. `run -verbose` logs every panel event, command and
reported value.

## Packages for others

```sh
go run ./tools/release -version 1.0     # dist/quickpad-macos.zip, dist/quickpad-windows.zip
```

The macOS zip holds `Quickpad.app` (for Apple Silicon and Intel), the Windows
zip `quickpad.exe`, and each a guide for the person using it
(`tools/release/guide.txt`). The programs are not signed by a known developer,
so macOS and Windows warn about them the first time; the guide says how to
get past that.

The app is signed "ad hoc" with `rcodesign`, which `mise install` provides.
That is needed: without a signature that names the app's bundle identifier,
macOS 15 refuses the app the local network even when the user has allowed it
under Privacy & Security > Local Network, and the panel is never found.

## Layout

- `cmd/quickpad`: the command line tool and the menu bar app (`app.go` for
  what it shows, `app_darwin.go` for the menu bar itself).
- `profiles/`: the built-in configuration, `reaper.yaml`, and the OSC pattern
  file for REAPER that goes with it.
- `internal/panel`: the panel side. Connects to a Raw Panel (TCP 9923), reads
  its controls from the topology, delivers events (press, release, turn) and
  takes LED and display feedback. Reconnects by itself and restores feedback.
- `internal/panel/paneltest`: a fake Quick Pad for tests and development
  without hardware. It replays what the real one sends.
- `internal/discover`: finds panels on the local network.
- `internal/target`: what the engine needs from an application. `osctarget`
  is the one implementation so far: OSC over UDP.
- `internal/osc`: OSC 1.0 encoding and decoding.
- `internal/config`: the configuration file.
- `internal/engine`: turns panel events into commands and reported values
  into LED and display feedback, as the configuration says.
- `internal/service`: runs a configuration from start to end: applications,
  panel (found again when it disappears) and engine. Used by the command
  line tool and the app.
- `internal/reaper`: sets up REAPER's OSC device.
- `tools/release`: builds the packages, including the app bundle and its
  icon.

Supporting another application that speaks OSC (Resolume Arena,
TouchDesigner) needs a new profile, not new code. An application that needs
another protocol needs a new `target.Target`.

## REAPER notes

- REAPER only reports a value when it changes. A program that starts after
  REAPER therefore asks for everything once: the profile sends action 41743
  ("Control surface: Refresh all surfaces") at start.
- The track controls follow the track that was last touched in REAPER.
- `Quickpad.ReaperOSC` is a cut-down `Default.ReaperOSC` with the same
  addresses, so the profile also works with the default pattern file. A
  profile that uses more addresses needs them added to the pattern file.

## The panel

The Quick Pad here is the UniSketch variant, running in Blue Pill Direct Mode:
a Raw Panel server on port 9923, plain-text ASCII only. Controls 1-6 are the
bottom row of four-way buttons, 7 and 8 the encoders at the top left, 9-12
the four-way buttons to their right. Every control has a 64x32 display above
it and an RGB light. Protocol reference:
<https://github.com/SKAARHOJ/Support/blob/master/Manuals/SKAARHOJ/SKAARHOJ%20Raw%20Panel%20Protocol%20Reference.pdf>
