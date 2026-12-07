QUICKPAD
Control REAPER from a SKAARHOJ Quick Pad.


WHAT YOU NEED

- A SKAARHOJ Quick Pad on the same network as this computer, in Blue Pill
  mode (for a UniSketch Quick Pad: https://wiki.skaarhoj.com/books/blue-pill-reactor/page/connecting-unisketch-controllers).
- REAPER on this computer. Start it once before the first step, so that it
  has saved its settings.


GETTING STARTED

1. Quit REAPER.
2. Start quickpad with a double click. It opens in a terminal window.
     Mac: the first time, macOS refuses to open a program it does not know.
          Open the Terminal app, type   xattr -cr   and a space, drag this
          folder into the window, press Enter. Then double click quickpad.
     Windows: if "Windows protected your PC" appears, choose "More info",
          then "Run anyway".
3. It asks "REAPER is not set up for the panel yet. Set it up now?". Press
   Enter. This adds the Quick Pad to REAPER's Preferences > Control/OSC/web
   (and keeps a copy of the settings as they were).
4. Start REAPER. The Quick Pad lights up and shows what each control does.

Leave the quickpad window open while you work. To stop, close it or press
Ctrl-C in it. It finds the panel by itself; if it does not, start it with
the panel's address from a terminal:   quickpad 192.168.1.50


THE CONTROLS

    ( 7 )  ( 8 )  [ 9 ]  [ 10 ]  [ 11 ]  [ 12 ]      7 and 8 are the knobs
    [ 1 ]  [ 2 ]  [ 3 ]  [ 4 ]   [ 5 ]   [ 6 ]

Always
    Knob 7   turn: move through the project     push: next page
    1        previous marker                    hold: go to the start
    2        next marker                        hold: go to the end
    3        stop
    4        play
    5        record
    6        undo                               hold: redo

Page "record"
    Knob 8   turn: choose the track             push: arm it (red: armed)
    9        input monitoring of the track
    10       metronome
    11       loop
    12       add a marker here                  hold: save the project

Page "mix"
    Knob 8   turn: volume of the track          push: arm it
    9, 10    previous track, next track
    11       solo
    12       mute

Page "setup"
    Knob 8   turn: tempo
    9        new track
    10       metronome
    11       loop
    12       save the project

Every display shows what its control does, and the lights show the state:
green while playing, blinking red while recording, and so on. "Hold" means
keeping the control down for half a second.


CHANGING WHAT THE CONTROLS DO

In a terminal, in this folder:   ./quickpad profile > quickpad.yaml
(Windows:   quickpad.exe profile > quickpad.yaml)
Edit quickpad.yaml, which explains itself, and start quickpad again. It
uses the quickpad.yaml next to it when there is one.


IF SOMETHING DOES NOT WORK

- The panel stays dark: is it in Blue Pill mode and on the same network?
  "quickpad find" lists the panels it can see.
- The panel shows the controls but REAPER does not react: in REAPER, look at
  Preferences > Control/OSC/web. There should be one device "Quickpad". If
  it is missing, quit REAPER and run "quickpad setup".
- "quickpad -verbose" shows everything the panel and REAPER send.
