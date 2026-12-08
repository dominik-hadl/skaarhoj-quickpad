package main

import (
	"regexp"
	"strings"
)

// The notes of a release are written in Markdown. This reads as much of it
// as such notes use, so that the app can show them as formatted text: titles,
// lists, bold, code and links.

type noteKind int

const (
	noteParagraph noteKind = iota
	noteHeading
	noteBullet
)

// noteSpan is a piece of text in one style.
type noteSpan struct {
	Text string
	Bold bool
	Code bool
	Link string // where it leads, "" if nowhere
}

// noteBlock is a paragraph, a title or an item of a list.
type noteBlock struct {
	Kind  noteKind
	Level int    // of an item: how deep it is in the list, from 0
	Mark  string // of an item: what goes in front of it, "•" or "1."
	Spans []noteSpan
}

// text is the block without its styles.
func (b noteBlock) text() string {
	var out strings.Builder
	for _, s := range b.Spans {
		out.WriteString(s.Text)
	}
	return out.String()
}

var (
	noteHeadingLine = regexp.MustCompile(`^#{1,6}\s+(.*?)\s*#*$`)
	noteBulletLine  = regexp.MustCompile(`^(\s*)(?:[-*+]|(\d+[.)]))\s+(.*)$`)
	noteRule        = regexp.MustCompile(`^\s*([-*_])(\s*[-*_]){2,}\s*$`)
	// In the order in which they are looked for at one place: code, a link,
	// bold, emphasis, an address.
	noteInline = regexp.MustCompile("`([^`]+)`" +
		`|\[([^\]]+)\]\(([^)\s]+)\)` +
		`|\*\*([^*]+)\*\*|__([^_]+)__` +
		`|\*([^*\s][^*]*)\*` +
		`|(https?://[^\s<>)]+)`)
)

// parseNotes reads Markdown into blocks.
func parseNotes(markdown string) []noteBlock {
	var blocks []noteBlock
	var open *noteBlock // a paragraph or item that the next line may go on with
	var text []string
	closeBlock := func() {
		if open != nil {
			open.Spans = parseSpans(strings.Join(text, " "))
			blocks = append(blocks, *open)
			open, text = nil, nil
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		switch {
		case strings.TrimSpace(line) == "" || noteRule.MatchString(line):
			closeBlock()
		case noteHeadingLine.MatchString(line):
			closeBlock()
			m := noteHeadingLine.FindStringSubmatch(line)
			blocks = append(blocks, noteBlock{Kind: noteHeading, Spans: parseSpans(m[1])})
		case noteBulletLine.MatchString(line):
			closeBlock()
			m := noteBulletLine.FindStringSubmatch(line)
			mark := "•"
			if m[2] != "" {
				mark = strings.TrimRight(m[2], ".)") + "."
			}
			open = &noteBlock{Kind: noteBullet, Level: min(len(strings.ReplaceAll(m[1], "\t", "  "))/2, 3), Mark: mark}
			text = []string{m[3]}
		case open != nil:
			text = append(text, strings.TrimSpace(line))
		default:
			open = &noteBlock{Kind: noteParagraph}
			text = []string{strings.TrimSpace(line)}
		}
	}
	closeBlock()
	return blocks
}

// parseSpans reads the styles within a line.
func parseSpans(line string) []noteSpan {
	var spans []noteSpan
	add := func(s noteSpan) {
		if s.Text != "" {
			spans = append(spans, s)
		}
	}
	for line != "" {
		at := noteInline.FindStringSubmatchIndex(line)
		if at == nil {
			break
		}
		group := func(n int) string {
			if at[2*n] < 0 {
				return ""
			}
			return line[at[2*n]:at[2*n+1]]
		}
		add(noteSpan{Text: line[:at[0]]})
		switch {
		case group(1) != "":
			add(noteSpan{Text: group(1), Code: true})
		case group(2) != "":
			add(noteSpan{Text: group(2), Link: group(3)})
		case group(4) != "":
			add(noteSpan{Text: group(4), Bold: true})
		case group(5) != "":
			add(noteSpan{Text: group(5), Bold: true})
		case group(6) != "":
			add(noteSpan{Text: group(6)}) // emphasis: shown as it is
		case group(7) != "":
			// Not the full stop or comma after an address.
			addr := strings.TrimRight(group(7), ".,;:!?")
			add(noteSpan{Text: addr, Link: addr})
			add(noteSpan{Text: group(7)[len(addr):]})
		}
		line = line[at[1]:]
	}
	add(noteSpan{Text: line})
	return spans
}

// notesLines estimates how many lines the notes take at a width of so many
// characters.
func notesLines(blocks []noteBlock, width int) int {
	lines := 0
	for _, b := range blocks {
		lines += (len([]rune(b.text()))+2*b.Level+3)/width + 1
	}
	return lines
}
