//go:build darwin

package main

import (
	"strings"

	"github.com/ebitengine/purego/objc"
)

// What is new in a version, as formatted text that can be scrolled, for the
// question whether to install it.

const (
	notesWidth     = 440.0
	notesMinHeight = 44.0
	notesMaxHeight = 260.0
	notesFontSize  = 12.0
	notesIndent    = 18.0 // of the text of an item behind its mark
	notesInset     = 8.0  // around the text
)

// notesText makes the attributed string for the notes. The caller releases
// it.
func notesText(blocks []noteBlock) objc.ID {
	font := class("NSFont")
	body := font.Send(sel("systemFontOfSize:"), notesFontSize)
	bold := font.Send(sel("boldSystemFontOfSize:"), notesFontSize)
	title := font.Send(sel("boldSystemFontOfSize:"), notesFontSize+1)
	code := font.Send(sel("monospacedSystemFontOfSize:weight:"), notesFontSize-1, 0.0)
	if code == 0 {
		code = body
	}
	// A colour that follows the light and the dark appearance.
	colour := class("NSColor").Send(sel("labelColor"))

	paragraph := func(first, rest, before float64) objc.ID {
		p := class("NSMutableParagraphStyle").Send(sel("new")).Send(sel("autorelease"))
		p.Send(sel("setFirstLineHeadIndent:"), first)
		p.Send(sel("setHeadIndent:"), rest)
		p.Send(sel("setParagraphSpacingBefore:"), before)
		p.Send(sel("setParagraphSpacing:"), 4.0)
		if rest > 0 {
			// The text of an item starts where its later lines do.
			const left = 0 // NSTextAlignmentLeft
			tab := class("NSTextTab").Send(sel("alloc")).Send(sel("initWithTextAlignment:location:options:"),
				left, rest, class("NSDictionary").Send(sel("dictionary"))).Send(sel("autorelease"))
			p.Send(sel("setTabStops:"), class("NSArray").Send(sel("arrayWithObject:"), tab))
		}
		return p
	}

	text := class("NSMutableAttributedString").Send(sel("new"))
	add := func(s string, font, para, link objc.ID) {
		if s == "" {
			return
		}
		attrs := class("NSMutableDictionary").Send(sel("dictionary"))
		attrs.Send(sel("setObject:forKey:"), font, nsString("NSFont"))
		attrs.Send(sel("setObject:forKey:"), colour, nsString("NSColor"))
		attrs.Send(sel("setObject:forKey:"), para, nsString("NSParagraphStyle"))
		if link != 0 {
			attrs.Send(sel("setObject:forKey:"), link, nsString("NSLink"))
		}
		str := nsString(strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "?"))
		if str == 0 {
			return
		}
		piece := class("NSAttributedString").Send(sel("alloc")).Send(sel("initWithString:attributes:"), str, attrs)
		text.Send(sel("appendAttributedString:"), piece)
		piece.Send(sel("release"))
	}

	for i, b := range blocks {
		before := 0.0
		if b.Kind == noteHeading && i > 0 {
			before = 8
		}
		para := paragraph(0, 0, before)
		if b.Kind == noteBullet {
			in := float64(b.Level) * notesIndent
			para = paragraph(in, in+notesIndent, 0)
			add(b.Mark+"\t", body, para, 0)
		}
		for _, s := range b.Spans {
			f := body
			switch {
			case b.Kind == noteHeading:
				f = title
			case s.Code:
				f = code
			case s.Bold:
				f = bold
			}
			var link objc.ID
			if strings.HasPrefix(s.Link, "https://") || strings.HasPrefix(s.Link, "http://") {
				link = class("NSURL").Send(sel("URLWithString:"), nsString(s.Link))
			}
			add(s.Text, f, para, link)
		}
		if i < len(blocks)-1 {
			add("\n", body, para, 0)
		}
	}
	return text
}

// notesView makes the view that shows the notes: as high as they are, and
// to be scrolled when they are long.
func notesView(blocks []noteBlock) objc.ID {
	scroll := class("NSTextView").Send(sel("scrollableTextView"))
	scroll.Send(sel("setFrame:"), nsRect{Size: nsSize{Width: notesWidth, Height: notesMaxHeight}})
	const bezel = 2 // NSBezelBorder
	scroll.Send(sel("setBorderType:"), bezel)
	scroll.Send(sel("setHasHorizontalScroller:"), false)
	scroll.Send(sel("setAutohidesScrollers:"), true)

	view := scroll.Send(sel("documentView"))
	view.Send(sel("setEditable:"), false)
	view.Send(sel("setSelectable:"), true) // to copy from, and for the links
	view.Send(sel("setTextContainerInset:"), nsSize{Width: notesInset - 4, Height: notesInset})
	text := notesText(blocks)
	view.Send(sel("textStorage")).Send(sel("setAttributedString:"), text)
	text.Send(sel("release"))

	// As high as the text is, measured if that works and else estimated.
	height := float64(notesLines(blocks, 62))*16 + 2*notesInset
	layout, container := view.Send(sel("layoutManager")), view.Send(sel("textContainer"))
	if layout != 0 && container != 0 {
		layout.Send(sel("ensureLayoutForTextContainer:"), container)
		used := objc.Send[nsRect](layout, sel("usedRectForTextContainer:"), container)
		if used.Size.Height > 0 && used.Size.Height < 100000 {
			height = used.Size.Height + 2*notesInset + 4
		}
	}
	height = min(max(height, notesMinHeight), notesMaxHeight)
	scroll.Send(sel("setFrame:"), nsRect{Size: nsSize{Width: notesWidth, Height: height}})
	return scroll
}
