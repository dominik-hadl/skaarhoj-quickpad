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
go run ./cmd/quickpad controls      # what every control does on every page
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

`quickpad controls` prints what every control does on every page, and
`quickpad controls -html controls.html` writes the same as a web page that
draws the panel once per page. Both are made from the configuration in use,
so they are right after the controls were changed too. The words come from
the `help` texts of the configuration; a control without them is described
by what it sends.

On macOS the same program is also a menu bar app: started from inside
`Quickpad.app` (or as `quickpad app`) it has no window, only an icon in the
menu bar whose menu shows how the panel and REAPER are doing, sets up
REAPER, shows what the controls do ("Show Controls", the web page of
`quickpad controls`), opens the controls file
(`~/Library/Application Support/Quickpad/quickpad.yaml`, reloaded when
saved), and starts the app at login. It logs to
`~/Library/Logs/Quickpad.log`. The app talks to AppKit through the
Objective-C runtime without cgo (`purego`), so it is built on any computer,
like everything else here.

A UniSketch panel in Blue Pill mode only takes its address from a router
(DHCP), so on a cable straight to the computer, or on a switch without a
router, it has none. `quickpad run -direct` (in the app: Settings > Direct Cable) gives it one: it answers DHCP on the adapters where this
computer has only a self-assigned address (169.254.x.x), which means that no
router answered there, with an address of the same kind, and ties its
connection to the panel to that adapter. Only devices with the hardware
address of a SKAARHOJ panel get one; the others that ask are listed (in the
app under Settings > Direct Cable, where they can be ticked; on the command
line they are named, and `-device ADDRESS` lets one in). It remembers the
devices and their addresses, so a panel that is still on is found again
after a restart of the program. This needs no admin rights on macOS; on Linux, where it is only
tested, it needs root.

`quickpad usb` talks to a UniSketch panel over its USB cable instead:
`-bluepill` switches Blue Pill mode on, and shows what the panel reports
while it restarts for that (whether it is in Blue Pill mode, which network
address it has); `-restart` only restarts it and shows that report.
The USB port is a maintenance console only; it does not carry the Raw Panel
protocol, so the panel is still controlled over the network.

`quickpad update` looks for a newer version among the releases of this
repository. The app does that when it starts and once a day, shows a newer
version in its menu, asks once about each (with the notes of the release as
formatted text) and, when asked to, downloads it, puts it in the place of the
app and starts again (`internal/update`). The notes of a release are Markdown;
the app shows titles, lists, bold, code and links. A release for that is the two packages of
`go run ./tools/release -version X.Y.Z` on a release tagged `vX.Y.Z`.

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
- `internal/sheet`: says in words what every control does, as text and as a
  web page, from a configuration.
- `internal/service`: runs a configuration from start to end: applications,
  panel (found again when it disappears) and engine. Used by the command
  line tool and the app.
- `internal/reaper`: sets up REAPER's OSC device.
- `internal/usbconsole`: the panel's USB console, for `quickpad usb`.
- `internal/update`: finds a newer release on GitHub, downloads its package
  and replaces the macOS app with it.
- `internal/direct`: for a panel on a cable without a router: a small DHCP
  server for the adapters without one, and connections tied to an adapter.
- `tools/release`: builds the packages, including the app bundle and its
  icon.

Supporting another application that speaks OSC (Resolume Arena,
TouchDesigner) needs a new profile, not new code. An application that needs
another protocol needs a new `target.Target`.

## What a control can show

Besides fixed texts and an LED that is lit while a reported value is on, a
control can show a level, such as that of a meter:

```yaml
8:
  text_from: /track/name
  meter: {from: /track/vu, mark: 0.82}   # a bar along the bottom of the display
9:
  text: LEVEL
  led: {level: /track/vu}                # green, yellow (from 0.75) and red (from 0.9)
```

The level is a number from 0 to 1. The bar is the "strength" scale of the
Raw Panel protocol's text command, with `mark` as its limit marker. A level
changes all the time while there is sound, and the panel is slow, so the
panel only gets the highest level of every quarter of a second, in 32 steps.

A display that shows reported values says "Waiting for" and the name of the
application (`name` of the target, "REAPER" for `app: reaper`) until that
application has reported anything at all. Whether an application has gone
away again cannot be told: REAPER sends nothing while nothing changes.

## REAPER notes

- REAPER only reports a value when it changes. A program that starts after
  REAPER therefore asks for everything once: the profile sends action 41743
  ("Control surface: Refresh all surfaces") at start.
- The track controls follow the track that was last touched in REAPER.
- `Quickpad.ReaperOSC` is a cut-down `Default.ReaperOSC` with the same
  addresses, so the profile also works with the default pattern file. A
  profile that uses more addresses needs them added to the pattern file.
  When the pattern file changes with a new version, REAPER has to be set up
  again; quickpad and the app say that its setup needs an update, and offer
  to do it.
- The meter is `TRACK_VU`: the average of the peaks of the left and the
  right channel, in dB, as a number from 0 to 1 over the range of REAPER's
  meters (Preferences > Appearance > Track Meters). REAPER sends it at most
  as often as its "Control surface display update frequency" says (15 Hz),
  and only when it has changed.
- REAPER does not report whether an action is on, except for the few that
  have a pattern of their own (`METRONOME`, `REPEAT`...). An LED can
  therefore not show the state of an action sent with `/action`.
- REAPER has no action that switches the count-in on and off: 40363 is
  "Options: Show metronome/pre-roll settings". The profile uses the one of
  the SWS extension, `_SWS_AWCOUNTRECTOG` ("SWS/AW: Toggle count-in before
  recording"), by name through `/action/str`. Without SWS it does nothing.
  Tap tempo is REAPER's own 1134 ("Transport: Tap tempo"). Names and IDs are
  in <https://www.extremraym.com/cloud/reaper-action-list/>.

## The panel

The Quick Pad here is the UniSketch variant, running in Blue Pill Direct Mode:
a Raw Panel server on port 9923, plain-text ASCII only. Controls 1-6 are the
bottom row of four-way buttons, 7 and 8 the encoders at the top left, 9-12
the four-way buttons to their right. Every control has a 64x32 display above
it and an RGB light. Protocol reference:
<https://github.com/SKAARHOJ/Support/blob/master/Manuals/SKAARHOJ/SKAARHOJ%20Raw%20Panel%20Protocol%20Reference.pdf>

## Licence

MIT, see [LICENSE](LICENSE).
