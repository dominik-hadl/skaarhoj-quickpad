package main

import (
	"reflect"
	"testing"
)

func TestParseNotes(t *testing.T) {
	notes := "## What is new\r\n\r\n" +
		"- **Updates**: Quickpad looks for a newer version\n  once a day.\n" +
		"- Run `xattr -cr /Applications/Quickpad.app` once.\n" +
		"  - a nested one, with snake_case_words and 2 * 3 * 4\n" +
		"1. first\n2) second\n\n" +
		"After updating, *quit* REAPER.\nSee [the guide](https://example.org/guide) or https://example.org/x.\n" +
		"---\n**Full Changelog**: https://github.com/a/b/compare/v1...v2"
	want := []noteBlock{
		{Kind: noteHeading, Spans: []noteSpan{{Text: "What is new"}}},
		{Kind: noteBullet, Mark: "•", Spans: []noteSpan{{Text: "Updates", Bold: true}, {Text: ": Quickpad looks for a newer version once a day."}}},
		{Kind: noteBullet, Mark: "•", Spans: []noteSpan{{Text: "Run "}, {Text: "xattr -cr /Applications/Quickpad.app", Code: true}, {Text: " once."}}},
		{Kind: noteBullet, Mark: "•", Level: 1, Spans: []noteSpan{{Text: "a nested one, with snake_case_words and 2 * 3 * 4"}}},
		{Kind: noteBullet, Mark: "1.", Spans: []noteSpan{{Text: "first"}}},
		{Kind: noteBullet, Mark: "2.", Spans: []noteSpan{{Text: "second"}}},
		{Kind: noteParagraph, Spans: []noteSpan{{Text: "After updating, "}, {Text: "quit"}, {Text: " REAPER. See "},
			{Text: "the guide", Link: "https://example.org/guide"}, {Text: " or "}, {Text: "https://example.org/x", Link: "https://example.org/x"}, {Text: "."}}},
		{Kind: noteParagraph, Spans: []noteSpan{{Text: "Full Changelog", Bold: true}, {Text: ": "},
			{Text: "https://github.com/a/b/compare/v1...v2", Link: "https://github.com/a/b/compare/v1...v2"}}},
	}
	got := parseNotes(notes)
	if len(got) != len(want) {
		t.Fatalf("%d blocks, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("block %d:\n got %+v\nwant %+v", i, got[i], want[i])
		}
	}
	if got := parseNotes("  \n\n"); len(got) != 0 {
		t.Errorf("empty notes: %+v", got)
	}
	if got := parseNotes("Plain words."); len(got) != 1 || got[0].text() != "Plain words." {
		t.Errorf("plain notes: %+v", got)
	}
	if lines := notesLines(want, 70); lines < len(want) || lines > len(want)+3 {
		t.Errorf("%d lines estimated for %d short blocks", lines, len(want))
	}
}
