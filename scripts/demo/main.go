// Command demo draws screens captured with tmux's `capture-pane -e -p` (text with SGR colour sequences) as PNG images,
// one per capture, for runs-gif.sh to join into docs/runs.gif. It draws the box-drawing and block characters itself,
// so that borders join whatever the font size.
//
//	go run . -cols 120 -rows 34 -o out/ a.ansi b.ansi ...
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

var (
	bgDefault = color.RGBA{0x0d, 0x11, 0x17, 0xff} // GitHub dark
	fgDefault = color.RGBA{0xc9, 0xd1, 0xd9, 0xff}
	ansi16    = [16]color.RGBA{
		{0x48, 0x4f, 0x58, 0xff}, {0xff, 0x7b, 0x72, 0xff}, {0x3f, 0xb9, 0x50, 0xff}, {0xd2, 0x99, 0x22, 0xff},
		{0x58, 0xa6, 0xff, 0xff}, {0xbc, 0x8c, 0xff, 0xff}, {0x39, 0xc5, 0xcf, 0xff}, {0xb1, 0xba, 0xc4, 0xff},
		{0x6e, 0x76, 0x81, 0xff}, {0xff, 0xa1, 0x98, 0xff}, {0x56, 0xd3, 0x64, 0xff}, {0xe3, 0xb3, 0x41, 0xff},
		{0x79, 0xc0, 0xff, 0xff}, {0xd2, 0xa8, 0xff, 0xff}, {0x56, 0xd4, 0xdd, 0xff}, {0xff, 0xff, 0xff, 0xff},
	}
)

type style struct {
	fg, bg                          *color.RGBA
	bold, faint, underline, reverse bool
}

type cell struct {
	r rune
	style
}

func color256(n int) color.RGBA {
	switch {
	case n < 16:
		return ansi16[n]
	case n < 232:
		levels := []uint8{0, 95, 135, 175, 215, 255}
		n -= 16
		return color.RGBA{levels[n/36], levels[n/6%6], levels[n%6], 0xff}
	default:
		g := uint8(8 + 10*(n-232))
		return color.RGBA{g, g, g, 0xff}
	}
}

// sgr applies the parameters of one SGR sequence to st.
func sgr(st *style, params string) {
	if params == "" {
		params = "0"
	}
	ps := strings.Split(strings.ReplaceAll(params, ":", ";"), ";")
	num := func(i int) int { n, _ := strconv.Atoi(ps[i]); return n }
	for i := 0; i < len(ps); i++ {
		p := num(i)
		switch {
		case p == 0:
			*st = style{}
		case p == 1:
			st.bold = true
		case p == 2:
			st.faint = true
		case p == 22:
			st.bold, st.faint = false, false
		case p == 4:
			st.underline = true
		case p == 24:
			st.underline = false
		case p == 7:
			st.reverse = true
		case p == 27:
			st.reverse = false
		case p >= 30 && p <= 37, p >= 90 && p <= 97, p >= 40 && p <= 47, p >= 100 && p <= 107:
			idx := p % 10
			if p >= 90 {
				idx += 8
			}
			c := ansi16[idx]
			if p < 40 || (p >= 90 && p <= 97) {
				st.fg = &c
			} else {
				st.bg = &c
			}
		case p == 39:
			st.fg = nil
		case p == 49:
			st.bg = nil
		case p == 38 || p == 48:
			var c color.RGBA
			if i+1 < len(ps) && num(i+1) == 5 && i+2 < len(ps) {
				c = color256(num(i + 2))
				i += 2
			} else if i+1 < len(ps) && num(i+1) == 2 && i+4 < len(ps) {
				c = color.RGBA{uint8(num(i + 2)), uint8(num(i + 3)), uint8(num(i + 4)), 0xff}
				i += 4
			} else {
				continue
			}
			if p == 38 {
				st.fg = &c
			} else {
				st.bg = &c
			}
		}
	}
}

// parse turns a capture into rows of cells, one rune per cell.
func parse(text string, cols, rows int) [][]cell {
	grid := make([][]cell, rows)
	for y := range grid {
		grid[y] = make([]cell, cols)
		for x := range grid[y] {
			grid[y][x].r = ' '
		}
	}
	var st style
	for y, line := range strings.Split(text, "\n") {
		if y >= rows {
			break
		}
		rs := []rune(line)
		x := 0
		for i := 0; i < len(rs); i++ {
			if rs[i] == 0x1b && i+1 < len(rs) && rs[i+1] == '[' {
				j := i + 2
				for j < len(rs) && (rs[j] < 0x40 || rs[j] > 0x7e) {
					j++
				}
				if j < len(rs) && rs[j] == 'm' {
					sgr(&st, string(rs[i+2:j]))
				}
				i = j
				continue
			}
			if x < cols {
				grid[y][x] = cell{r: rs[i], style: st}
			}
			x++
		}
	}
	return grid
}

func blend(a, b color.RGBA, t float64) color.RGBA {
	mix := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
	return color.RGBA{mix(a.R, b.R), mix(a.G, b.G), mix(a.B, b.B), 0xff}
}

type canvas struct {
	img          *image.RGBA
	cellW, cellH int
	thick        int
}

func (c *canvas) plot(x, y int, col color.RGBA, a float64) {
	if a <= 0 || !image.Pt(x, y).In(c.img.Rect) {
		return
	}
	if a > 1 {
		a = 1
	}
	c.img.SetRGBA(x, y, blend(c.img.RGBAAt(x, y), col, a))
}

func (c *canvas) fill(r image.Rectangle, col color.RGBA) {
	draw.Draw(c.img, r, image.NewUniform(col), image.Point{}, draw.Src)
}

// box draws the box-drawing and block characters the view uses, so that lines join across cells. It reports
// whether r was one of them.
func (c *canvas) box(r rune, left, top int, col color.RGBA) bool {
	w, h, t := c.cellW, c.cellH, c.thick
	lx, ly := left+(w-t)/2, top+(h-t)/2 // the lines' top-left pixels
	hline := func(x0, x1 int) { c.fill(image.Rect(x0, ly, x1, ly+t), col) }
	vline := func(y0, y1 int) { c.fill(image.Rect(lx, y0, lx+t, y1), col) }
	cx, cy := float64(lx)+float64(t)/2, float64(ly)+float64(t)/2 // the lines' centres
	rad := math.Min(math.Min(cx-float64(left), float64(left+w)-cx), math.Min(cy-float64(top), float64(top+h)-cy))
	arc := func(dx, dy float64) { // a quarter circle bending from the centre towards (dx, dy)
		ox, oy := cx+dx*rad, cy+dy*rad
		for y := top; y < top+h; y++ {
			for x := left; x < left+w; x++ {
				px, py := float64(x)+0.5, float64(y)+0.5
				if (px-ox)*dx > 0 || (py-oy)*dy > 0 {
					continue
				}
				d := math.Abs(math.Hypot(px-ox, py-oy) - rad)
				c.plot(x, y, col, float64(t)/2+0.5-d)
			}
		}
		if dx > 0 {
			hline(int(math.Floor(ox)), left+w)
		} else {
			hline(left, int(math.Ceil(ox)))
		}
		if dy > 0 {
			vline(int(math.Floor(oy)), top+h)
		} else {
			vline(top, int(math.Ceil(oy)))
		}
	}
	switch r {
	case '─':
		hline(left, left+w)
	case '│':
		vline(top, top+h)
	case '╭':
		arc(1, 1)
	case '╮':
		arc(-1, 1)
	case '╰':
		arc(1, -1)
	case '╯':
		arc(-1, -1)
	case '▌':
		c.fill(image.Rect(left, top, left+w/2, top+h), col)
	case '▐':
		c.fill(image.Rect(left+w/2, top, left+w, top+h), col)
	case '█':
		c.fill(image.Rect(left, top, left+w, top+h), col)
	default:
		return false
	}
	return true
}

func loadFace(path string, size float64) font.Face {
	data, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	f, err := opentype.Parse(data)
	if err != nil {
		panic(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	return face
}

func main() {
	cols := flag.Int("cols", 120, "columns")
	rows := flag.Int("rows", 34, "rows")
	size := flag.Float64("size", 16, "font size in pixels")
	pad := flag.Int("pad", 16, "padding in pixels")
	out := flag.String("o", ".", "output directory")
	fontDir := flag.String("font-dir", "/usr/share/fonts/truetype/dejavu",
		"directory with DejaVuSansMono.ttf and DejaVuSansMono-Bold.ttf")
	flag.Parse()

	regular := loadFace(filepath.Join(*fontDir, "DejaVuSansMono.ttf"), *size)
	bold := loadFace(filepath.Join(*fontDir, "DejaVuSansMono-Bold.ttf"), *size)
	adv, _ := regular.GlyphAdvance('M')
	m := regular.Metrics()
	cellW, cellH := adv.Round(), int(math.Round(*size*1.25))
	baseline := (cellH-(m.Ascent+m.Descent).Round())/2 + m.Ascent.Round()
	thick := max(1, int(math.Round(*size/14)))

	for _, in := range flag.Args() {
		text, err := os.ReadFile(in)
		if err != nil {
			panic(err)
		}
		grid := parse(string(text), *cols, *rows)
		img := image.NewRGBA(image.Rect(0, 0, 2**pad+*cols*cellW, 2**pad+*rows*cellH))
		c := &canvas{img: img, cellW: cellW, cellH: cellH, thick: thick}
		c.fill(img.Rect, bgDefault)
		for y, row := range grid {
			for x, cl := range row {
				left, top := *pad+x*cellW, *pad+y*cellH
				fg, bg := fgDefault, bgDefault
				if cl.fg != nil {
					fg = *cl.fg
				}
				if cl.bg != nil {
					bg = *cl.bg
				}
				if cl.reverse {
					fg, bg = bg, fg
				}
				if cl.faint {
					fg = blend(fg, bg, 0.45)
				}
				if bg != bgDefault {
					c.fill(image.Rect(left, top, left+cellW, top+cellH), bg)
				}
				if cl.underline {
					c.fill(image.Rect(left, top+baseline+2, left+cellW, top+baseline+2+thick), fg)
				}
				if cl.r == ' ' || c.box(cl.r, left, top, fg) {
					continue
				}
				face := regular
				if cl.bold {
					face = bold
				}
				d := font.Drawer{Dst: img, Src: image.NewUniform(fg), Face: face,
					Dot: fixed.P(left, top+baseline)}
				d.DrawString(string(cl.r))
			}
		}
		name := filepath.Join(*out, strings.TrimSuffix(filepath.Base(in), filepath.Ext(in))+".png")
		f, err := os.Create(name)
		if err != nil {
			panic(err)
		}
		if err := png.Encode(f, img); err != nil {
			panic(err)
		}
		f.Close()
		fmt.Println(name)
	}
}
