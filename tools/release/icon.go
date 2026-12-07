package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
)

// The app's icon is drawn here rather than kept as a picture: a dark tile
// with the Quick Pad's two knobs and ten buttons, lit in the colours the
// REAPER profile gives them.

type rgb struct{ r, g, b float64 }

var (
	tileTop    = rgb{0.21, 0.22, 0.25}
	tileBottom = rgb{0.10, 0.10, 0.12}
	padColors  = [2][6]rgb{
		{{0.66, 0.42, 0.95}, {0.95, 0.30, 0.28}, {0.30, 0.82, 0.42}, {0.98, 0.82, 0.25}, {0.30, 0.55, 0.98}, {0.30, 0.82, 0.90}},
		{{0.30, 0.82, 0.90}, {0.30, 0.82, 0.90}, {0.92, 0.93, 0.95}, {0.30, 0.82, 0.42}, {0.95, 0.30, 0.28}, {0.98, 0.66, 0.22}},
	}
)

// roundedBox is the distance from a point to a box with rounded corners,
// negative inside. The box is centred on the origin.
func roundedBox(x, y, halfW, halfH, radius float64) float64 {
	dx, dy := math.Abs(x)-halfW+radius, math.Abs(y)-halfH+radius
	return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - radius
}

// drawIcon draws the icon size pixels wide. All measures are in units of a
// 1024 pixel icon.
func drawIcon(size int) image.Image {
	const (
		full   = 1024.0
		margin = 100.0 // macOS icons leave room around the tile
		tile   = full - 2*margin
		corner = 185.0
		cell   = 118.0 // distance between pads
		pad    = 88.0
	)
	scale := full / float64(size)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	// cover turns a distance into how much of a pixel is covered.
	cover := func(d float64) float64 { return math.Min(math.Max(0.5-d/scale, 0), 1) }

	for py := range size {
		for px := range size {
			x, y := (float64(px)+0.5)*scale-full/2, (float64(py)+0.5)*scale-full/2
			alpha := cover(roundedBox(x, y, tile/2, tile/2, corner))
			if alpha == 0 {
				continue
			}
			t := (y + tile/2) / tile
			c := rgb{
				tileTop.r + (tileBottom.r-tileTop.r)*t,
				tileTop.g + (tileBottom.g-tileTop.g)*t,
				tileTop.b + (tileBottom.b-tileTop.b)*t,
			}
			for row := range 2 {
				for col := range 6 {
					cx, cy := (float64(col)-2.5)*cell, (float64(row)-0.5)*cell*1.25
					radius := 20.0
					if row == 0 && col < 2 {
						radius = pad / 2 // the knobs are round
					}
					if a := cover(roundedBox(x-cx, y-cy, pad/2, pad/2, radius)); a > 0 {
						p := padColors[row][col]
						c = rgb{c.r + (p.r-c.r)*a, c.g + (p.g-c.g)*a, c.b + (p.b-c.b)*a}
					}
				}
			}
			img.SetNRGBA(px, py, color.NRGBA{
				R: uint8(c.r*255 + 0.5), G: uint8(c.g*255 + 0.5), B: uint8(c.b*255 + 0.5), A: uint8(alpha*255 + 0.5),
			})
		}
	}
	return img
}

// icns packs the icon in the sizes macOS wants into an .icns file: a list
// of pictures, each with a four letter type and its length.
func icns() ([]byte, error) {
	var body bytes.Buffer
	for _, entry := range []struct {
		kind string
		size int
	}{
		{"ic11", 32}, {"ic12", 64}, {"ic07", 128}, {"ic08", 256}, {"ic09", 512}, {"ic10", 1024},
	} {
		var picture bytes.Buffer
		if err := png.Encode(&picture, drawIcon(entry.size)); err != nil {
			return nil, err
		}
		body.WriteString(entry.kind)
		binary.Write(&body, binary.BigEndian, uint32(picture.Len()+8))
		body.Write(picture.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	binary.Write(&out, binary.BigEndian, uint32(body.Len()+8))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}
