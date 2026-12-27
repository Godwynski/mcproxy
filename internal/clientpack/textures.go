package clientpack

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
)

// The game plays fire and water as 32 square frames stacked in one picture, and so do ours.
const (
	frames    = 32
	fireSize  = 16
	fireTop   = 5 // the tallest flame, of 16 rows: about the bottom third
	waterFade = 96
	glassSize = 16
	blurSize  = 256 // the game's own pumpkin picture has this size
)

type palette [3]color.NRGBA // from the bottom of a flame to its tip

var (
	fireColors = palette{{255, 236, 140, 255}, {255, 160, 40, 255}, {214, 72, 16, 220}}
	soulColors = palette{{214, 255, 255, 255}, {84, 216, 226, 255}, {24, 132, 160, 220}}
)

func drawings(o Options) ([]entry, error) {
	type picture struct {
		name string
		img  image.Image
	}
	var pictures []picture
	if o.LowFire {
		pictures = append(pictures,
			picture{"textures/blocks/fire_0.png", flames(fireColors, 0)},
			picture{"textures/blocks/fire_1.png", flames(fireColors, 7)},
			picture{"textures/blocks/soul_fire_0.png", flames(soulColors, 0)},
			picture{"textures/blocks/soul_fire_1.png", flames(soulColors, 7)})
	}
	if o.ClearWater {
		pictures = append(pictures,
			picture{"textures/blocks/water_still_grey.png", ripples(16)},
			picture{"textures/blocks/water_flow_grey.png", ripples(32)})
	}
	if o.ClearGlass {
		pictures = append(pictures, picture{"textures/blocks/glass.png", clearGlass()})
	}
	if o.NoPumpkinBlur {
		pictures = append(pictures, picture{"textures/misc/pumpkinblur.png", image.NewNRGBA(image.Rect(0, 0, blurSize, blurSize))})
	}
	var out []entry
	for _, p := range pictures {
		var buf bytes.Buffer
		if err := png.Encode(&buf, p.img); err != nil {
			return nil, fmt.Errorf("draw %s: %w", p.name, err)
		}
		out = append(out, entry{p.name, buf.Bytes()})
	}
	return out, nil
}

// wave goes 0..n..0 as i runs through period steps. Whole numbers only, so every machine draws the same.
func wave(i, period, n int) int {
	i %= period
	if i > period/2 {
		i = period - i
	}
	return i * n * 2 / period
}

// flames draws low flames that flicker and end where they began.
func flames(c palette, shift int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, fireSize, fireSize*frames))
	for f := range frames {
		for x := range fireSize {
			// Two tongues side by side, each column flickering at its own moment.
			height := 1 + wave(x+shift, 8, 2) + wave(f+x*11+shift, 16, 1) + wave(f*3+x*5, frames, 1)
			height = min(height, fireTop)
			for up := range height {
				tone := c[min(up*len(c)/height, len(c)-1)]
				img.SetNRGBA(x, (f+1)*fireSize-1-up, tone)
			}
		}
	}
	return img
}

// clearGlass leaves only the four corners of a pane, enough to see that there is glass. The game draws a
// pixel of glass fully or not at all, so there is no half-transparent one.
func clearGlass() *image.NRGBA {
	const corner = 2
	img := image.NewNRGBA(image.Rect(0, 0, glassSize, glassSize))
	for y := range glassSize {
		for x := range glassSize {
			c := color.NRGBA{226, 240, 246, 0} // the hidden pixels keep the colour, so nothing dark shows from afar
			dx, dy := min(x, glassSize-1-x), min(y, glassSize-1-y)
			if (dx == 0 && dy <= corner) || (dy == 0 && dx <= corner) {
				c.A = 255
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

// ripples draws thin, slowly moving lines on faint grey; the game tints it with the colour of the biome.
func ripples(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size*frames))
	for f := range frames {
		for y := range size {
			for x := range size {
				grey := uint8(160)
				if (y+wave(x+f, size, 3)+f*size/frames)%8 == 0 {
					grey = 200
				}
				img.SetNRGBA(x, f*size+y, color.NRGBA{grey, grey, grey, waterFade})
			}
		}
	}
	return img
}
