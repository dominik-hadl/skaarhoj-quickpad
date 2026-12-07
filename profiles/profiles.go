// Package profiles holds the ready-made configurations that are built into
// the program.
package profiles

import _ "embed"

// Reaper is the configuration for REAPER, used when no configuration file is
// given.
//
//go:embed reaper.yaml
var Reaper []byte

// ReaperOSC is the pattern file that "quickpad setup" installs into REAPER.
//
//go:embed Quickpad.ReaperOSC
var ReaperOSC []byte

// ReaperOSCName is the name REAPER knows that pattern file by.
const ReaperOSCName = "Quickpad"
