package gosvg

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Shapes that are larger than their outline, or that need pixels of another band.
var bandShapes = map[string]string{
	"horizontal":  `<path d="M20 100H180" stroke="red" stroke-width="3"/>`,
	"vertical":    `<line x1="64" x2="64" y1="10" y2="190" stroke="red" stroke-width="3"/>`,
	"thick":       `<path d="M20 100H180M100 95L180 96" fill="none" stroke="red" stroke-width="90"/>`,
	"miter":       `<path d="M90 190L100 90L110 190" fill="none" stroke="red" stroke-width="8" stroke-miterlimit="40"/>`,
	"square cap":  `<path d="M100 90V100" stroke="red" stroke-width="80" stroke-linecap="square"/>`,
	"round point": `<path d="M100 100H100" stroke="red" stroke-width="80" stroke-linecap="round"/>`,
	"hairline":    `<path d="M10 64H190M10 128.5H190" stroke="red" stroke-width="0.1"/>`,
	"scaled":      `<g transform="scale(1 9) skewX(20)"><path d="M10 12H150" stroke="red" stroke-width="9"/></g>`,
	"marker":      `<marker id="a" markerWidth="30" markerHeight="30" refX="15" refY="15" overflow="visible"><circle cx="15" cy="15" r="20" fill="blue"/></marker><path d="M40 100H160" stroke="red" marker-start="url(#a)" marker-end="url(#a)"/>`,
	"shadow":      `<filter id="a" x="-2" y="-9" width="5" height="19"><feDropShadow dx="5" dy="60" stdDeviation="9"/></filter><rect x="50" y="40" width="90" height="12" fill="red" filter="url(#a)"/>`,
	"wide blur":   `<filter id="a" x="-3" y="-3" width="7" height="7"><feGaussianBlur stdDeviation="30"/></filter><rect x="80" y="80" width="40" height="40" fill="red" filter="url(#a)"/>`,
	"rotated":     `<filter id="a" x="-1" y="-1" width="3" height="3"><feGaussianBlur stdDeviation="6"/></filter><g transform="rotate(35 100 100)"><rect x="60" y="80" width="80" height="40" fill="red" filter="url(#a)"/></g>`,
	"clip":        `<clipPath id="a"><circle cx="100" cy="100" r="70"/></clipPath><path d="M10 100H190" stroke="red" stroke-width="120" clip-path="url(#a)"/>`,
	"mask":        `<mask id="a" maskUnits="userSpaceOnUse" x="0" y="0" width="200" height="200"><path d="M100 10V190" stroke="#fff" stroke-width="70"/></mask><path d="M10 100H190" stroke="red" stroke-width="120" mask="url(#a)"/>`,
	"opacity":     `<g opacity="0.5"><path d="M10 100H190" stroke="red" stroke-width="50"/><path d="M100 10V190" stroke="blue" stroke-width="50"/></g>`,
	"curve":       `<path d="M170.5 3.1C-60 60 260 120 30.2 197.7" fill="none" stroke="red" stroke-width="7"/>`,
	"thin curve":  `<path d="M170.5 3.1C-60 60 260 120 30.2 197.7" fill="none" stroke="red" stroke-width="0.4"/>`,
	"dash butt":   `<circle cx="100" cy="100" r="12" fill="none" stroke="red" stroke-width="40" stroke-dasharray="7 3"/>`,
	"dash square": `<circle cx="100" cy="100" r="12" fill="none" stroke="red" stroke-width="40" stroke-linecap="square" stroke-dasharray="7 3"/>`,
	"dash round":  `<path d="M74.17 45.78L27.87 185.45L68.09 6.77C14 113.43 190.75 189.97 13.33 137" fill="none" stroke="red" stroke-width="21.91" stroke-linecap="round" stroke-dasharray="7 3"/>`,
	"dash text":   `<text x="50" y="115.33" font-size="53" fill="none" stroke="blue" stroke-width="30" stroke-linecap="square" stroke-dasharray="7 3">Agj</text>`,
	"offset":      `<filter id="a" x="-2" y="-2" width="5" height="5"><feOffset dy="-40"/></filter><rect x="80" y="80" width="40" height="40" fill="red" filter="url(#a)"/>`,
	"crisp":       `<path d="M10 3L190 197C0 90 200 80 7 9" fill="none" stroke="red" stroke-width="0.4" shape-rendering="crispEdges"/>`,
	"hard stop":   `<radialGradient id="a"><stop offset="0.5" stop-color="red"/><stop offset="0.5" stop-color="blue"/></radialGradient><circle cx="99.3" cy="98.1" r="90" fill="url(#a)"/>`,
	"nested blur": `<filter id="a" x="-1" y="-1" width="3" height="3"><feGaussianBlur stdDeviation="9"/></filter><g transform="rotate(20 100 100)" filter="url(#a)"><path d="M60 90H140" stroke="red" stroke-width="30" transform="rotate(50 100 100)" filter="url(#a)"/></g>`,
	"feImage":     `<filter id="a" x="0" y="0" width="1" height="1"><feImage href="#b"/></filter><defs><path id="b" d="M150 0C-60 40 190 90 10 160" fill="none" stroke="red" stroke-width="5"/></defs><rect x="20" y="20" width="160" height="160" filter="url(#a)"/>`,
	"nested svg":  `<image width="200" height="200" href="data:image/svg+xml;utf8,&lt;svg xmlns='http://www.w3.org/2000/svg' width='200' height='200'>&lt;path d='M170 3C-60 60 260 120 30 197' fill='none' stroke='red' stroke-width='7'/>&lt;/svg>"/>`,
}

// randomPicture is an SVG body with shapes, lines, curves and text that have random strokes, filters, masks and groups.
func randomPicture(r *rand.Rand) string {
	var b strings.Builder
	pick := func(s ...string) string { return s[r.IntN(len(s))] }
	// Half of the numbers are whole: edges on a pixel border are a special case.
	n := func(from, to float64) string {
		v := from + float64(r.Float64()*(to-from)) // float64: without a fused multiply-add, which only some processors have
		if r.IntN(2) == 0 {
			return fmt.Sprint(int(v))
		}
		return fmt.Sprintf("%.2f", v)
	}
	at := func() string { return n(-20, 220) + " " + n(-20, 220) }
	paint := func() string { return pick("red", "blue", "#1234", "#0a0", "url(#g)", "url(#r)", "url(#p)") }
	fmt.Fprintf(&b, `<linearGradient id="g" x2="%s" y2="%s"><stop stop-color="red"/><stop offset="1" stop-color="#00f8"/></linearGradient>`, n(0, 2), n(0, 2))
	fmt.Fprintf(&b, `<radialGradient id="r"><stop offset="0.6" stop-color="red"/><stop offset="0.6" stop-color="blue"/></radialGradient>`)
	fmt.Fprintf(&b, `<pattern id="p" width="%s" height="7" patternUnits="userSpaceOnUse"><path d="M0 3L9 5" stroke="green"/></pattern>`, n(5, 20))
	fmt.Fprintf(&b, `<filter id="f" x="-2" y="-2" width="5" height="5"><feGaussianBlur stdDeviation="%s"/></filter>`, n(1, 25))
	fmt.Fprintf(&b, `<filter id="s" x="-2" y="-2" width="5" height="5"><feDropShadow %s %s stdDeviation="%s"/></filter>`,
		pick("", `dx="`+n(-20, 20)+`"`), pick("", `dy="`+n(-40, 40)+`"`), n(1, 8))
	fmt.Fprintf(&b, `<clipPath id="c"><circle cx="%s" cy="%s" r="%s"/></clipPath>`, n(0, 200), n(0, 200), n(20, 110))
	fmt.Fprintf(&b, `<mask id="k"><path d="M%sQ%s %sz" fill="url(#g)" stroke="#fff" stroke-width="9"/></mask>`, at(), at(), at())
	fmt.Fprintf(&b, `<marker id="m" orient="auto" overflow="visible" markerWidth="4" markerHeight="4"><path d="M0 -%s L%s 0L0 3z" fill="green"/></marker>`, n(1, 6), n(1, 9))
	effect := func() string {
		return pick("", "", "", `filter="url(#f)"`, `filter="url(#s)"`, `clip-path="url(#c)"`, `mask="url(#k)"`, `opacity="0.5"`)
	}
	open := 0
	for range 2 + r.IntN(7) {
		if r.IntN(3) == 0 {
			fmt.Fprintf(&b, `<g transform="%s" %s>`, pick("rotate("+n(0, 90)+" 99 99)", "scale(1 2)", "skewX(15)", "translate(3.3 -7.7)"), effect())
			open++
		}
		style := fmt.Sprintf(`fill="%s" stroke="%s" stroke-width="%s" stroke-linecap="%s" stroke-linejoin="%s" stroke-miterlimit="%s" stroke-dasharray="%s" shape-rendering="%s" %s`,
			pick("none", "none", paint()), paint(), pick("0.2", "0.5", "1", n(0, 5), n(0, 60)), pick("butt", "round", "square"), pick("miter", "round", "bevel"), n(1, 30),
			pick("none", "7 3", "9 5", "0.7 1.3"), pick("auto", "auto", "auto", "crispEdges"), effect())
		switch r.IntN(8) {
		case 0:
			fmt.Fprintf(&b, `<path d="M%s%s%s" %s/>`, at(), pick("H", "V"), n(0, 200), style)
		case 1:
			fmt.Fprintf(&b, `<path d="M%sL%s" marker-end="url(#m)" %s/>`, at(), at(), style)
		case 2:
			fmt.Fprintf(&b, `<path d="M%sL%sL%sz" marker-mid="url(#m)" %s/>`, at(), at(), at(), style)
		case 3, 4:
			fmt.Fprintf(&b, `<path d="M%sC%s %s %sS%s %s" %s/>`, at(), at(), at(), at(), at(), at(), style)
		case 5:
			fmt.Fprintf(&b, `<path d="M%sQ%s %sA%s %s 30 1 0 %s" %s/>`, at(), at(), at(), n(9, 90), n(9, 90), at(), style)
		case 6:
			fmt.Fprintf(&b, `<ellipse cx="%s" cy="%s" rx="%s" ry="%s" %s/>`, n(0, 200), n(0, 200), n(1, 120), n(1, 120), style)
		case 7:
			fmt.Fprintf(&b, `<text x="%s" y="%s" font-size="%s" %s>Agj line</text>`, n(-20, 120), n(20, 220), n(5, 90), style)
		}
	}
	return b.String() + strings.Repeat("</g>", open)
}

// compare counts the pixels that differ in a premultiplied channel, and returns the largest difference.
func compare(got, want *image.NRGBA) (pixels, most int) {
	for i := 0; i < len(got.Pix); i += 4 {
		d := 0
		for c := range 4 {
			a, b := int(got.Pix[i+c]), int(want.Pix[i+c])
			if c < 3 {
				a, b = a*int(got.Pix[i+3])/255, b*int(want.Pix[i+3])/255
			}
			d = max(d, a-b, b-a)
		}
		if d > 0 {
			pixels++
		}
		most = max(most, d)
	}
	return pixels, most
}

// checkBands draws a picture in one piece, in bands and as a crop.
func checkBands(t *testing.T, one, bands *Renderer, name, body string, heights ...int) {
	t.Helper()
	svg := svgOf(200, 200, body)
	want := render(t, one, svg, Picture{DPI: 192})
	check := func(how string, got, want *image.NRGBA) {
		t.Helper()
		if n, most := compare(got, want); n > 0 {
			t.Errorf("%s, %s: %d pixels differ, at most by %d\n%s", name, how, n, most, svg)
		}
	}
	for _, rows := range heights {
		bands.rows = rows
		check(fmt.Sprint("bands of ", rows), render(t, bands, svg, Picture{DPI: 192}), want)
	}
	crop := image.Rect(33, 101, 290, 260)
	part := image.NewNRGBA(crop)
	draw.Draw(part, crop, want, crop.Min, draw.Src)
	check("crop", render(t, one, svg, Picture{DPI: 192, Crop: crop}), part)

	// The original program is the judge of one piece: go test -run Bands, with RESVG set to resvg 0.51.0.
	if program := os.Getenv("RESVG"); program != "" {
		file := filepath.Join(t.TempDir(), "a.svg")
		if err := os.WriteFile(file, svg, 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := exec.Command(program, "--zoom", "2", "--skip-system-fonts", "--use-font-file", "testdata/fonts/latin.ttf", "--font-family", "Noto Sans", file, "-c").Output()
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if n, most := compare(want, img.(*image.NRGBA)); most > 1 {
			t.Errorf("%s: %d pixels differ from resvg, at most by %d\n%s", name, n, most, svg)
		}
	}
}

func bandRenderers(t testing.TB) (one, bands *Renderer) {
	font, err := os.ReadFile("testdata/fonts/latin.ttf")
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Fonts: Fonts{Files: [][]byte{font}, Default: "Noto Sans"}}
	one, bands = newRenderer(t, opt), newRenderer(t, opt)
	one.rows = maxSide
	return one, bands
}

func TestBandsOfShapes(t *testing.T) {
	one, bands := bandRenderers(t)
	for name, body := range bandShapes {
		checkBands(t, one, bands, name, body, 5, 64) // in thin bands, a shape that reaches past its box loses rows
	}
}

func TestBandsOfRandomPictures(t *testing.T) {
	one, bands := bandRenderers(t)
	for seed := range uint64(15) {
		checkBands(t, one, bands, fmt.Sprint("seed ", seed), randomPicture(rand.New(rand.NewPCG(seed, 1))), 16, 64)
	}
}

// The renderer draws a picture of more than 8191 pixels in tiles.
func TestBandsOfTiles(t *testing.T) {
	one, bands := bandRenderers(t)
	bands.rows = 700
	svg := svgOf(20, 200, `<radialGradient id="r"><stop offset="0.6" stop-color="red"/><stop offset="0.6" stop-color="blue"/></radialGradient>
		<clipPath id="c"><circle cx="10" cy="180" r="15"/></clipPath>
		<path d="M17 1C-9 60 29 120 3 199" fill="none" stroke="url(#r)" stroke-width="3"/>
		<path d="M1 1L19 199M3 181.99H18" stroke="green" stroke-width="0.01"/>
		<path d="M0 0H20V200z" fill="blue" opacity="0.4" clip-path="url(#c)"/>`)
	if n, most := compare(render(t, bands, svg, Picture{Scale: 45}), render(t, one, svg, Picture{Scale: 45})); n > 0 {
		t.Errorf("%d pixels differ, at most by %d", n, most)
	}
}

// The hash is the same for each processor. A new engine or a new generator can change it: then check the pictures with RESVG
// and take the hash that both CI jobs print.
func TestSameBytesOnEachProcessor(t *testing.T) {
	one, _ := bandRenderers(t)
	h := sha256.New()
	names := slices.Sorted(maps.Keys(bandShapes))
	for _, name := range names {
		h.Write(render(t, one, svgOf(200, 200, bandShapes[name]), Picture{}).Pix)
	}
	for seed := range uint64(100) {
		h.Write(render(t, one, svgOf(200, 200, randomPicture(rand.New(rand.NewPCG(seed, 3)))), Picture{}).Pix)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "5da0922cc30a1032c24f8dd7cb11b984dfada96280cc017b1c40d90b33df4ba4" {
		t.Errorf("the hash of the pictures is %s on %s", got, runtime.GOARCH)
	}
}

func FuzzBands(f *testing.F) {
	one, bands := bandRenderers(f)
	f.Add(uint64(3))
	f.Fuzz(func(t *testing.T, seed uint64) {
		checkBands(t, one, bands, fmt.Sprint("seed ", seed), randomPicture(rand.New(rand.NewPCG(seed, 2))), 16, 64)
	})
}
