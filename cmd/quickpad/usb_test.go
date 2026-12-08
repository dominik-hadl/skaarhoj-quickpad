package main

import (
	"strings"
	"testing"

	"github.com/dominik-hadl/skaarhoj-quickpad/internal/usbconsole"
)

func TestUSBSummary(t *testing.T) {
	type report = usbconsole.Report
	for name, tc := range map[string]struct {
		report report
		want   []string // a part of each line
	}{
		"not a panel":          {report{}, []string{"Is this the right port"}},
		"running":              {report{Recognised: true, Running: true}, []string{"it is running", "usb -bluepill", "usb -restart", "finds the panel"}},
		"switched on":          {report{Recognised: true, Restarted: true, Started: true, BluePill: true, Sent: true, Address: "192.168.2.219"}, []string{"is switched on", "192.168.2.219."}},
		"switched on, no DHCP": {report{Recognised: true, Restarted: true, Started: true, BluePill: true, Sent: true, Address: "0.0.0.0", NoAddress: true}, []string{"is switched on", "no router"}},
		"command ignored":      {report{Recognised: true, Sent: true}, []string{"did not react"}},
		"command, not seen":    {report{Recognised: true, Restarted: true, Gap: true, Sent: true}, []string{"not confirmed"}},
		"command, no effect":   {report{Recognised: true, Restarted: true, Started: true, Sent: true, Address: "192.168.10.99"}, []string{"did not announce", "192.168.10.99, for its own"}},
		"on already":           {report{Recognised: true, Started: true, BluePill: true}, []string{"is in Blue Pill mode"}},
		"off, as the user's":   {report{Recognised: true, Restarted: true, Started: true, Address: "192.168.10.99"}, []string{"is not in Blue Pill mode", "192.168.10.99, for its own"}},
		"start missed":         {report{Recognised: true, Restarted: true, Started: true, Gap: true}, []string{"not known"}},
		"start not finished":   {report{Recognised: true, Restarted: true}, []string{"not known"}},
	} {
		got := usbSummary(tc.report)
		if len(got) != len(tc.want) {
			t.Errorf("%s: %q, want %d lines", name, got, len(tc.want))
			continue
		}
		for i, want := range tc.want {
			if !strings.Contains(got[i], want) {
				t.Errorf("%s: line %d is %q, want it to mention %q", name, i, got[i], want)
			}
		}
	}
}
