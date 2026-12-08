package sheet

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

// holdNote explains the one word of the sheet that needs it.
const holdNote = `"Hold" means keeping a control down for half a second.`

// Text returns the sheet as plain text, for a terminal.
func (s Sheet) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "What the controls do, from %s\n", s.Source)
	if len(s.Layout) > 0 {
		b.WriteString("\n")
		for _, row := range s.Layout {
			b.WriteString("   ")
			for _, c := range row {
				if c.Knob {
					fmt.Fprintf(&b, " ( %d )", c.ID)
				} else {
					fmt.Fprintf(&b, " [ %d ]", c.ID)
				}
			}
			b.WriteString("\n")
		}
	}
	section := func(title string, controls []Control) {
		if len(controls) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s\n", title)
		for _, c := range controls {
			name := c.Name()
			if len(c.Lines) == 0 {
				// It only shows something: say what.
				fmt.Fprintf(&b, "    %-8s %s\n", name, strings.Join(nonEmpty(c.Title, c.Text, c.Text2), " / "))
			}
			for _, line := range c.Lines {
				fmt.Fprintf(&b, "    %-8s %s: %s\n", name, line.Label, line.Text)
				name = ""
			}
		}
	}
	section("On every page", s.Always)
	for _, p := range s.Pages {
		section(fmt.Sprintf("Page %q", p.Name), p.Own)
	}
	fmt.Fprintf(&b, "\n%s\n", holdNote)
	return b.String()
}

func nonEmpty(texts ...string) []string {
	var out []string
	for _, t := range texts {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// HTML returns the sheet as a web page that needs nothing else: one drawing
// of the panel per page, with every control as it is on that page.
func (s Sheet) HTML() ([]byte, error) {
	columns := 1
	for _, p := range s.Pages {
		for _, row := range p.Rows {
			columns = max(columns, len(row))
		}
	}
	var b bytes.Buffer
	err := page.Execute(&b, struct {
		Sheet
		Columns  int
		HoldNote string
	}{s, columns, holdNote})
	return b.Bytes(), err
}

var page = template.Must(template.New("sheet").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Quick Pad controls</title>
<style>
  :root {
    --ground: #f3f2ee; --card: #ffffff; --ink: #1d1d1b; --soft: #6a6963; --rule: #dcdad3;
    --glass: #101010; --lit: #f4f3ea; --mark: #a8480c;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --ground: #171716; --card: #222221; --ink: #ecebe5; --soft: #a09f97; --rule: #3a3a37;
      --glass: #000000; --lit: #f4f3ea; --mark: #f0a868;
    }
  }
  * { box-sizing: border-box; }
  body {
    margin: 0; padding: 2rem 1rem 3rem; background: var(--ground); color: var(--ink);
    font: 15px/1.45 -apple-system, BlinkMacSystemFont, "Segoe UI", Helvetica, Arial, sans-serif;
  }
  main { max-width: 78rem; margin: 0 auto; }
  h1 { font-size: 1.6rem; margin: 0 0 .2rem; }
  h2 { font-size: 1.15rem; margin: 2.2rem 0 .7rem; }
  h2 small { font-weight: normal; color: var(--soft); margin-left: .4rem; }
  p.note { color: var(--soft); margin: 0 0 .3rem; }
  .panel { overflow-x: auto; padding-bottom: .3rem; }
  .row { display: grid; grid-template-columns: repeat({{.Columns}}, minmax(10.5rem, 1fr)); gap: .6rem; margin-bottom: .6rem; }
  .control { background: var(--card); border: 1px solid var(--rule); border-radius: .6rem; padding: .6rem; }
  .control.empty { background: none; border-style: dashed; }
  .head { display: flex; align-items: center; gap: .45rem; margin-bottom: .5rem; }
  .number {
    display: inline-flex; align-items: center; justify-content: center; min-width: 1.7rem; height: 1.7rem;
    padding: 0 .3rem; border: 1.5px solid var(--ink); border-radius: .35rem; font-weight: 600; font-size: .9rem;
  }
  .knob .number { border-radius: 1rem; }
  .kind { color: var(--soft); font-size: .8rem; }
  .display {
    background: var(--glass); color: var(--lit); border-radius: .3rem; aspect-ratio: 2 / 1; padding: .35rem .4rem;
    display: flex; flex-direction: column; text-align: center; overflow: hidden; position: relative;
    font-family: ui-monospace, "SF Mono", Menlo, Consolas, monospace; margin-bottom: .55rem;
  }
  .title { font-size: .72rem; line-height: 1.5; border-radius: .15rem; white-space: nowrap; overflow: hidden; }
  .title.value { background: var(--lit); color: var(--glass); }
  .title.label { border-bottom: 1px solid var(--lit); }
  .texts { flex: 1; display: flex; flex-direction: column; justify-content: center; font-weight: 600; white-space: nowrap; }
  .texts .one { font-size: 1.15rem; }
  .texts .two { font-size: .8rem; }
  .bar { position: absolute; left: 0; right: 0; bottom: 0; height: .28rem; border-bottom: 1px solid var(--lit); }
  .bar::before { content: ""; position: absolute; left: 0; bottom: 0; height: 100%; width: 60%; background: var(--lit); }
  .bar::after { content: ""; position: absolute; left: 82%; bottom: 0; height: 150%; width: 1px; background: var(--lit); }
  dl { margin: 0; display: grid; grid-template-columns: auto 1fr; gap: .15rem .5rem; font-size: .88rem; }
  dt { color: var(--soft); white-space: nowrap; }
  dd { margin: 0; }
  dt.does { color: var(--mark); font-weight: 600; }
  .nothing { color: var(--soft); font-size: .88rem; }
  @media print {
    :root { --ground: #fff; --card: #fff; --ink: #000; --soft: #444; --rule: #999; --glass: #fff; --lit: #000; --mark: #000; }
    body { padding: 0; font-size: 11px; }
    .display { border: 1px solid #000; }
    .row { grid-template-columns: repeat({{.Columns}}, minmax(0, 1fr)); }
    section, .control { break-inside: avoid; }
  }
</style>
</head>
<body>
<main>
<h1>Quick Pad controls</h1>
<p class="note">What every control does on every page, from {{.Source}}.</p>
<p class="note">{{.HoldNote}} A value that the application reports is named in ‹brackets›.</p>
{{range .Pages}}
<section>
<h2>Page “{{.Name}}”</h2>
<div class="panel">
{{range .Rows}}<div class="row">
{{range .}}<div class="control{{if .Knob}} knob{{end}}{{if .Empty}} empty{{end}}">
  <div class="head"><span class="number">{{.ID}}</span><span class="kind">{{if .Knob}}knob{{else}}button{{end}}{{if .Always}}, every page{{end}}</span></div>
  {{if .Empty}}<div class="nothing">Not used on this page.</div>{{else -}}
  <div class="display">
    {{if .Title}}<div class="title {{if .Label}}label{{else}}value{{end}}">{{.Title}}</div>{{end}}
    <div class="texts">{{if .Text2}}<div class="two">{{.Text}}</div><div class="two">{{.Text2}}</div>{{else}}<div class="one">{{.Text}}</div>{{end}}</div>
    {{if .Meter}}<div class="bar"></div>{{end}}
  </div>
  <dl>{{range .Lines}}<dt{{if .Does}} class="does"{{end}}>{{.Label}}</dt><dd>{{.Text}}</dd>{{end}}</dl>
  {{- end}}
</div>
{{end}}</div>
{{end}}</div>
</section>
{{end}}
</main>
</body>
</html>
`))
