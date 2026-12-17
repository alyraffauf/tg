package app

import (
	"image"
	"image/color"
	"math"
	"unicode/utf16"
)

var avatarGradientPalette = [7]color.NRGBA{
	{R: 0xf0, G: 0x71, B: 0x78, A: 0xff},
	{R: 0xf7, G: 0x8c, B: 0x6c, A: 0xff},
	{R: 0xff, G: 0xcb, B: 0x6b, A: 0xff},
	{R: 0xc3, G: 0xe8, B: 0x8d, A: 0xff},
	{R: 0x89, G: 0xdd, B: 0xff, A: 0xff},
	{R: 0x82, G: 0xaa, B: 0xff, A: 0xff},
	{R: 0xc7, G: 0x92, B: 0xea, A: 0xff},
}

type gradientStop struct {
	offset float64
	color  color.NRGBA
}

type gradientGlow struct {
	x       float64
	y       float64
	r       float64
	opacity float64
	color   color.NRGBA
}

type avatarGradient struct {
	angle float64
	stops []gradientStop
	glow  gradientGlow
}

type mulberry32 uint32

func (m *mulberry32) next() float64 {
	*m += 0x6d2b79f5
	a := uint32(*m)
	t := (a ^ (a >> 15)) * (1 | a)
	t = (t + ((t ^ (t >> 7)) * (61 | t))) ^ t
	return float64(t^(t>>14)) / 4294967296.0
}

func hashAvatarSeed(seed string) uint32 {
	var h uint32 = 2166136261
	for _, unit := range utf16.Encode([]rune(seed)) {
		h = (h ^ uint32(unit)) * 16777619
	}
	return h
}

func roundPlaces(value, scale float64) float64 {
	return math.Round(value*scale) / scale
}

func avatarGradientForSeed(seed string) avatarGradient {
	rand := mulberry32(hashAvatarSeed(seed))
	angle := math.Round(rand.next() * 360.0)
	count := 3 + int(rand.next()*3.0)
	direction := 1
	if rand.next() < 0.5 {
		direction = -1
	}
	paletteLen := len(avatarGradientPalette)
	start := int(rand.next() * float64(paletteLen))
	stops := make([]gradientStop, count)
	for i := range count {
		idx := ((start+direction*i)%paletteLen + paletteLen) % paletteLen
		stops[i] = gradientStop{
			offset: roundPlaces(float64(i)/float64(count-1)*100.0, 10),
			color:  avatarGradientPalette[idx],
		}
	}
	glow := gradientGlow{
		x:       roundPlaces(0.2+rand.next()*0.6, 100),
		y:       roundPlaces(0.15+rand.next()*0.5, 100),
		r:       roundPlaces(0.55+rand.next()*0.35, 100),
		opacity: roundPlaces(0.25+rand.next()*0.2, 100),
		color:   avatarGradientPalette[int(rand.next()*float64(paletteLen))%paletteLen],
	}
	return avatarGradient{angle: angle, stops: stops, glow: glow}
}

func (g avatarGradient) draw(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	rad := -g.angle * math.Pi / 180.0
	sin, cos := math.Sin(rad), math.Cos(rad)
	fSize := float64(size)
	for y := range size {
		py := (float64(y) + 0.5) / fSize
		dy := py - 0.5
		for x := range size {
			px := (float64(x) + 0.5) / fSize
			dx := px - 0.5
			gx := 0.5 + dx*cos - dy*sin
			gy := 0.5 + dx*sin + dy*cos
			baseR, baseG, baseB := g.linear(clamp01((gx + gy) / 2.0))
			dist := math.Hypot(px-g.glow.x, py-g.glow.y) / g.glow.r
			alpha := g.glow.opacity * (1.0 - clamp01(dist))
			img.SetNRGBA(x, y, color.NRGBA{
				R: clampByte(baseR + (float64(g.glow.color.R)-baseR)*alpha),
				G: clampByte(baseG + (float64(g.glow.color.G)-baseG)*alpha),
				B: clampByte(baseB + (float64(g.glow.color.B)-baseB)*alpha),
				A: 0xff,
			})
		}
	}
	return img
}

func (g avatarGradient) linear(t float64) (r, gr, b float64) {
	pct := t * 100.0
	after := len(g.stops) - 1
	for i, stop := range g.stops {
		if stop.offset >= pct {
			after = i
			break
		}
	}
	if after == 0 {
		c := g.stops[0].color
		return float64(c.R), float64(c.G), float64(c.B)
	}
	from, to := g.stops[after-1], g.stops[after]
	span := math.Max(to.offset-from.offset, 1e-9)
	mix := clamp01((pct - from.offset) / span)
	return float64(from.color.R) + (float64(to.color.R)-float64(from.color.R))*mix,
		float64(from.color.G) + (float64(to.color.G)-float64(from.color.G))*mix,
		float64(from.color.B) + (float64(to.color.B)-float64(from.color.B))*mix
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func clampByte(v float64) uint8 {
	rounded := math.Round(v)
	if rounded <= 0 {
		return 0
	}
	if rounded >= 255 {
		return 255
	}
	return uint8(rounded)
}
