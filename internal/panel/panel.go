package panel

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	rawpanellib "github.com/SKAARHOJ/rawpanel-lib"
	rwp "github.com/SKAARHOJ/rawpanel-lib/ibeam_rawpanel"
	"github.com/SKAARHOJ/rawpanel-lib/topology"
)

const (
	pingInterval = 3 * time.Second
	// A panel answers every ping, so this much silence means the connection
	// is dead even if TCP has not noticed yet.
	silenceLimit = 10 * time.Second
	// How long to wait for the panel to describe itself before saying so.
	describeWarnAfter = 5 * time.Second
	// A panel that says BSY and never RDY is not left waiting forever.
	busyLimit = 3 * time.Second
)

// Panel is a connection to one Raw Panel. Create it with New, start it with
// Run and read Events. Feedback set with SetLED and SetText is remembered and
// sent again whenever the panel reconnects or wakes up, so callers only ever
// say what the panel should show.
type Panel struct {
	addr string
	log  *slog.Logger

	events    chan Event
	toPanel   chan []*rwp.InboundMessage
	fromPanel chan []*rwp.OutboundMessage
	connCh    chan connChange

	mu        sync.Mutex
	connected bool // TCP connection is up
	ready     bool // panel has described itself; feedback may be sent
	gotTopo   bool // topology received on this connection
	// UniSketch panels say BSY when they cannot take more for a moment and
	// RDY when they can again. Feedback that changes meanwhile is held back
	// and the controls concerned are noted in dirty.
	busy      bool
	busySince time.Time
	dirty     map[uint32]bool
	info      Info
	controls  []Control
	avail     map[uint32]uint32
	topoJSON  string
	topoSVG   string
	leds      map[uint32]LED
	texts     map[uint32]Text
}

type connChange struct {
	up       bool
	binary   bool
	conn     net.Conn
	errorMsg string
}

// New returns a Panel for the Raw Panel server at addr ("host:port"; the
// default Raw Panel port is 9923).
func New(addr string, logger *slog.Logger) *Panel {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Panel{
		addr:      addr,
		log:       logger,
		events:    make(chan Event, 256),
		toPanel:   make(chan []*rwp.InboundMessage, 256),
		fromPanel: make(chan []*rwp.OutboundMessage, 64),
		connCh:    make(chan connChange, 4),
		avail:     map[uint32]uint32{},
		dirty:     map[uint32]bool{},
		leds:      map[uint32]LED{},
		texts:     map[uint32]Text{},
	}
}

// Events delivers what happens on the panel. It must be read continuously
// while Run is running.
func (p *Panel) Events() <-chan Event { return p.events }

// Info returns what is known about the connected panel.
func (p *Panel) Info() Info {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.info
}

// Controls returns the panel's controls, ordered by ID. It is empty until the
// first Connected event.
func (p *Panel) Controls() []Control {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]Control, len(p.controls))
	copy(out, p.controls)
	for i := range out {
		out[i].Available = p.availableLocked(out[i].ID)
	}
	return out
}

// Topology returns the raw topology (JSON and SVG) as sent by the panel.
func (p *Panel) Topology() (jsonText, svg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.topoJSON, p.topoSVG
}

// SetLED sets the LED feedback of a control.
func (p *Panel) SetLED(id uint32, led LED) {
	if led.Brightness == Off {
		led = LED{} // colour and blink are irrelevant when off
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.leds[id]; ok && old == led {
		return
	}
	p.leds[id] = led
	p.deliverLocked(id, ledState(id, led))
}

// SetText sets the display content of a control.
func (p *Panel) SetText(id uint32, text Text) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.texts[id]; ok && old == text {
		return
	}
	p.texts[id] = text
	p.deliverLocked(id, textState(id, text))
}

// Run connects to the panel and keeps the connection alive, reconnecting when
// it is lost, until ctx is cancelled.
func (p *Panel) Run(ctx context.Context) {
	connDone := make(chan struct{})
	go func() {
		defer close(connDone)
		rawpanellib.ConnectToPanel(p.addr, p.toPanel, p.fromPanel, ctx, nil,
			func(errorMsg string, binary bool, conn net.Conn) {
				p.notifyConn(ctx, connChange{up: true, binary: binary, conn: conn, errorMsg: errorMsg})
			},
			func(bool) { p.notifyConn(ctx, connChange{}) },
			nil)
	}()

	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()

	var (
		conn        net.Conn
		lastRx      time.Time
		connectedAt time.Time
		warned      bool
	)
	for {
		select {
		case <-ctx.Done():
			// The reader may be blocked handing us a message; keep taking
			// them until it has shut down.
			for {
				select {
				case <-connDone:
					return
				case <-p.fromPanel:
				case <-p.connCh:
				}
			}

		case c := <-p.connCh:
			if c.up {
				conn, lastRx, connectedAt, warned = c.conn, time.Now(), time.Now(), false
				if c.errorMsg != "" {
					p.log.Warn("panel refused the connection", "reason", c.errorMsg)
				}
				p.mu.Lock()
				p.connected, p.gotTopo, p.busy = true, false, false
				p.dirty = map[uint32]bool{}
				p.info = Info{Binary: c.binary}
				p.mu.Unlock()
				p.send(&rwp.InboundMessage{Command: &rwp.Command{
					SendPanelInfo:         true,
					ReportHWCavailability: true,
					SendPanelTopology:     true,
					SetHeartBeatTimer:     &rwp.HeartBeatTimer{Value: uint32(pingInterval / time.Millisecond)},
				}})
			} else {
				conn = nil
				p.mu.Lock()
				wasReady := p.ready
				p.connected, p.ready = false, false
				p.avail = map[uint32]uint32{}
				p.mu.Unlock()
				if wasReady {
					p.emit(ctx, Event{Kind: Disconnected})
				}
			}

		case msgs := <-p.fromPanel:
			lastRx = time.Now()
			for _, msg := range msgs {
				p.handle(ctx, msg)
			}

		case <-ticker.C:
			if conn == nil {
				continue
			}
			if time.Since(lastRx) > silenceLimit {
				p.log.Warn("panel went silent, reconnecting", "addr", p.addr)
				conn.Close()
				conn = nil
				continue
			}
			p.send(&rwp.InboundMessage{FlowMessage: rwp.InboundMessage_PING})
			p.mu.Lock()
			ready := p.ready
			if p.busy && time.Since(p.busySince) > busyLimit {
				p.log.Warn("panel stayed busy, sending anyway")
				p.endBusyLocked()
			}
			p.mu.Unlock()
			if !ready && !warned && time.Since(connectedAt) > describeWarnAfter {
				warned = true
				p.log.Warn("panel is connected but has not sent its model and topology")
			}
		}
	}
}

func (p *Panel) notifyConn(ctx context.Context, c connChange) {
	select {
	case p.connCh <- c:
	case <-ctx.Done():
	}
}

func (p *Panel) emit(ctx context.Context, e Event) {
	select {
	case p.events <- e:
	case <-ctx.Done():
	}
}

// send queues messages for the panel if it is connected.
func (p *Panel) send(msgs ...*rwp.InboundMessage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sendLocked(msgs...)
}

func (p *Panel) sendLocked(msgs ...*rwp.InboundMessage) {
	if !p.connected {
		// The library reads this channel as a "retry now" signal while it is
		// disconnected, so nothing may be queued then.
		return
	}
	select {
	case p.toPanel <- msgs:
	default:
		p.log.Warn("panel is not taking messages, dropping feedback")
	}
}

func (p *Panel) handle(ctx context.Context, msg *rwp.OutboundMessage) {
	if msg.FlowMessage == rwp.OutboundMessage_PING {
		p.send(&rwp.InboundMessage{FlowMessage: rwp.InboundMessage_ACK})
	}
	if m := msg.ErrorMessage; m != nil {
		p.log.Warn("panel reported an error", "message", m.Message)
	}
	if m := msg.Message; m != nil {
		p.log.Info("panel message", "message", m.Message)
	}

	p.mu.Lock()
	switch msg.FlowMessage {
	case rwp.OutboundMessage_BSY:
		p.busy, p.busySince = true, time.Now()
	case rwp.OutboundMessage_RDY, rwp.OutboundMessage_PING:
		p.endBusyLocked()
	}
	if pi := msg.PanelInfo; pi != nil {
		// ASCII panels send one field per line, so merge what arrives.
		setIf(&p.info.Model, pi.Model)
		setIf(&p.info.Serial, pi.Serial)
		setIf(&p.info.Name, pi.Name)
		setIf(&p.info.Version, pi.SoftwareVersion)
		setIf(&p.info.Platform, pi.Platform)
	}
	if pt := msg.PanelTopology; pt != nil {
		if pt.Svgbase != "" {
			p.topoSVG = pt.Svgbase
		}
		if pt.Json != "" {
			controls, err := parseTopology(pt.Json)
			if err != nil {
				p.log.Error("cannot read the panel topology", "err", err)
			} else {
				p.topoJSON, p.controls, p.gotTopo = pt.Json, controls, true
			}
		}
	}
	for id, value := range msg.HWCavailability {
		was := p.availableLocked(id)
		p.avail[id] = value
		if p.ready && !was && value != 0 {
			// The control appeared (panel woke up, module attached) and
			// knows nothing of its feedback.
			p.restoreLocked(id)
		}
	}
	becameReady := !p.ready && p.connected && p.info.Model != "" && p.gotTopo
	if becameReady {
		p.ready = true
		for _, c := range p.controls {
			p.restoreLocked(c.ID)
		}
	}
	p.mu.Unlock()

	if becameReady {
		p.emit(ctx, Event{Kind: Connected})
	}
	for _, ev := range msg.Events {
		if e, ok := translate(ev); ok {
			p.emit(ctx, e)
		}
	}
}

func (p *Panel) availableLocked(id uint32) bool {
	value, known := p.avail[id]
	return !known || value != 0
}

// deliverLocked sends one piece of feedback for a control, if the panel can
// take it now. If it cannot, the feedback stays remembered and goes out when
// the panel is ready, the control appears or the panel stops being busy.
func (p *Panel) deliverLocked(id uint32, msg *rwp.InboundMessage) {
	switch {
	case !p.ready || !p.availableLocked(id):
	case p.busy:
		p.dirty[id] = true
	default:
		p.sendLocked(msg)
	}
}

// restoreLocked sends all remembered feedback of one control.
func (p *Panel) restoreLocked(id uint32) {
	if led, ok := p.leds[id]; ok {
		p.deliverLocked(id, ledState(id, led))
	}
	if text, ok := p.texts[id]; ok {
		p.deliverLocked(id, textState(id, text))
	}
}

func (p *Panel) endBusyLocked() {
	if !p.busy {
		return
	}
	p.busy = false
	dirty := p.dirty
	p.dirty = map[uint32]bool{}
	for id := range dirty {
		p.restoreLocked(id)
	}
}

func setIf(dst *string, value string) {
	if value != "" {
		*dst = value
	}
}

func translate(ev *rwp.HWCEvent) (Event, bool) {
	e := Event{Control: ev.HWCID}
	switch {
	case ev.Binary != nil:
		e.Kind = Release
		if ev.Binary.Pressed {
			e.Kind = Press
		}
		e.Edge = Edge(ev.Binary.Edge)
	case ev.Pulsed != nil:
		e.Kind, e.Value = Turn, int(ev.Pulsed.Value)
	case ev.Absolute != nil:
		e.Kind, e.Value = Absolute, int(ev.Absolute.Value)
	case ev.Speed != nil:
		e.Kind, e.Value = Speed, int(ev.Speed.Value)
	default:
		return e, false
	}
	return e, true
}

func parseTopology(jsonText string) ([]Control, error) {
	var top topology.Topology
	if err := json.Unmarshal([]byte(jsonText), &top); err != nil {
		return nil, err
	}
	var controls []Control
	for i := range top.HWc {
		hwc := &top.HWc[i]
		if hwc.Type == 0 { // disabled
			continue
		}
		def := top.GetTypeDefWithOverride(hwc)
		c := Control{
			ID:     hwc.Id,
			Label:  strings.ReplaceAll(hwc.Txt, "|", " "),
			Desc:   def.Desc,
			Input:  def.In,
			Output: def.Out,
			X:      hwc.X,
			Y:      hwc.Y,
		}
		// Parameters such as "ar,steps=16" follow the input type.
		switch in, _, _ := strings.Cut(def.In, ","); in {
		case "b", "gpi":
			c.Kind = KindButton
		case "b4", "b2v", "b2h":
			c.Kind = KindFourWay
		case "pb":
			c.Kind, c.Push = KindEncoder, true
		case "p", "pi":
			c.Kind = KindEncoder
		}
		if d := def.Disp; d != nil && d.W > 0 {
			c.Display = &Display{W: d.W, H: d.H, Type: d.Type}
		}
		controls = append(controls, c)
	}
	sort.Slice(controls, func(i, j int) bool { return controls[i].ID < controls[j].ID })
	return controls, nil
}

func ledState(id uint32, led LED) *rwp.InboundMessage {
	state := &rwp.HWCState{HWCIDs: []uint32{id}, HWCMode: &rwp.HWCMode{BlinkPattern: uint32(led.Blink)}}
	switch led.Brightness {
	case On:
		state.HWCMode.State = rwp.HWCMode_ON
	case Dim:
		state.HWCMode.State = rwp.HWCMode_DIMMED
	default:
		state.HWCMode.State = rwp.HWCMode_OFF
	}
	if led.Brightness != Off {
		state.HWCColor = &rwp.HWCColor{ColorRGB: &rwp.ColorRGB{
			Red: uint32(led.Color.R), Green: uint32(led.Color.G), Blue: uint32(led.Color.B),
		}}
	}
	return &rwp.InboundMessage{States: []*rwp.HWCState{state}}
}

// Limits of the ASCII encoding, which UniSketch and Link IO panels use: text
// lines hold 24 characters, and the whole command 63 characters of printable
// ASCII.
const (
	maxLine  = 24
	maxTitle = 16
	// What is left of the 63 characters for the three texts together, and
	// how much of that the numbers of a meter take.
	maxTexts   = 50
	meterChars = 14
)

func textState(id uint32, text Text) *rwp.InboundMessage {
	t := &rwp.HWCText{
		// Formatting 7 hides the numeric value field; it also keeps the
		// message non-empty so that an empty Text clears the tile.
		Formatting:     rwp.HWCText_FormattingE(7),
		Title:          clean(text.Title, maxTitle),
		SolidHeaderBar: !text.Label,
		Textline1:      clean(text.Line1, maxLine),
		Textline2:      clean(text.Line2, maxLine),
	}
	if t.Textline2 != "" {
		t.PairMode = rwp.HWCText_PairModeE(1)
	}
	budget := maxTexts
	if m := text.Meter; m.Show {
		// The "strength" scale of the protocol: a bar along the bottom edge,
		// filled up to the value, which formatting 7 keeps from being printed
		// as a number. A panel wants both limit markers set; one that is at
		// the end of the range is not drawn.
		budget -= meterChars
		level := min(max(m.Level, 0), MeterFull)
		mark := MeterFull
		if m.Mark > 0 && m.Mark < MeterFull {
			mark = m.Mark
		}
		t.IntegerValue = int32(level)
		t.Scale = &rwp.HWCText_ScaleM{
			ScaleType: rwp.HWCText_ScaleM_ST_STRENGTH,
			RangeLow:  0,
			RangeHigh: MeterFull,
			LimitLow:  0,
			LimitHigh: int32(mark),
		}
	}
	// Keep the ASCII form within its 63 characters by trimming the longest
	// field first.
	for len(t.Title)+len(t.Textline1)+len(t.Textline2) > budget {
		longest := &t.Textline1
		if len(t.Textline2) > len(*longest) {
			longest = &t.Textline2
		}
		if len(t.Title) > len(*longest) {
			longest = &t.Title
		}
		*longest = (*longest)[:len(*longest)-1]
	}
	return &rwp.InboundMessage{States: []*rwp.HWCState{{HWCIDs: []uint32{id}, HWCText: t}}}
}

// clean makes s safe for a display: printable ASCII only, no field separator,
// at most max characters.
func clean(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= max {
			break
		}
		switch {
		case r == '|':
			b.WriteByte('/')
		case r >= 32 && r < 127:
			b.WriteRune(r)
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}
