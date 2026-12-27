package gosvg

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"math"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
)

func text(family, s string) []byte {
	return svgOf(300, 40, fmt.Sprintf(`<text x="5" y="30" font-size="20" font-family="%s">%s</text>`, family, s))
}

func TestFontErrors(t *testing.T) {
	latin := readFile(t, "testdata/fonts/latin.ttf")
	hebrew := readFile(t, "testdata/fonts/hebrew.ttf")
	for name, c := range map[string]struct {
		fonts Fonts
		svg   []byte
		want  string // empty for no error
	}{
		"no fonts":       {Fonts{}, text("Some Family", "a"), `no font for the family "Some Family"`},
		"no default":     {Fonts{Files: [][]byte{latin}}, text("Some Family", "a"), `no font for the family "Some Family"`},
		"known family":   {Fonts{Files: [][]byte{latin}}, text("Some Family, Noto Sans", "a"), ""},
		"default":        {Fonts{Files: [][]byte{latin}, Default: "Noto Sans"}, text("Some Family", "a"), ""},
		"generic family": {Fonts{Files: [][]byte{latin}, Default: "Noto Sans"}, text("monospace", "a"), ""},
		"no character":   {Fonts{Files: [][]byte{latin}}, text("Noto Sans", "a世"), "no font for the character '世' (U+4E16)"},
		"fallback":       {Fonts{Files: [][]byte{latin, hebrew}}, text("Noto Sans", "aש"), ""},
		"broken font":    {Fonts{Files: [][]byte{latin, []byte("no font")}}, text("Noto Sans", "a"), "font file 1: not a TrueType"},
		"in a clip path": {Fonts{}, svgOf(9, 9, `<clipPath id="c"><text>a</text></clipPath><path d="M0 0H9V9H0z" clip-path="url(#c)"/>`), "no font"},
	} {
		r := newRenderer(t, Options{Fonts: c.fonts})
		for range 2 { // the second time, the worker has the fonts
			_, err := r.PNG(t.Context(), c.svg, Picture{})
			if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("%s: error %v, want %q", name, err, c.want)
			}
		}
	}
}

func TestFontFolder(t *testing.T) {
	dir := fstest.MapFS{
		"a/latin.TTF": {Data: readFile(t, "testdata/fonts/latin.ttf")},
		"broken.ttf":  {Data: []byte("no font")},
		"readme.txt":  {Data: []byte("text")},
	}
	r := newRenderer(t, Options{Fonts: Fonts{Dirs: append(SystemFonts()[:0], dir)}})
	if _, err := r.PNG(t.Context(), text("Noto Sans", "abc"), Picture{}); err != nil {
		t.Error(err)
	}
	if n := len(r.fonts.files); n != 1 {
		t.Errorf("%d fonts, want 1", n)
	}
}

func TestImageFunction(t *testing.T) {
	var file bytes.Buffer
	if err := png.Encode(&file, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	missing := errors.New("missing")
	r := newRenderer(t, Options{Image: func(_ context.Context, href string) ([]byte, error) {
		calls.Add(1)
		switch href {
		case "a.png":
			return file.Bytes(), nil
		case "a.svg": // an image in an image cannot load a file
			return svgOf(4, 4, `<path d="M0 0H4V4H0z"/><image href="a.svg" width="4" height="4"/>`), nil
		case "a.txt":
			return []byte("text"), nil
		}
		return nil, missing
	}})
	r.rows = 7
	for _, href := range []string{"a.png", "a.svg"} {
		calls.Store(0)
		img := render(t, r, svgOf(100, 100, `<image href="`+href+`" width="100" height="100"/>`), Picture{})
		if got := img.NRGBAAt(50, 50); got.R != 0 || got.A != 255 {
			t.Errorf("%s: colour %v", href, got)
		}
		if n := calls.Load(); n != 1 {
			t.Errorf("%s: %d calls, want 1", href, n)
		}
	}
	if _, err := r.PNG(t.Context(), svgOf(9, 9, `<image href="b.png"/>`), Picture{}); !errors.Is(err, missing) {
		t.Errorf("error %v, want the error of the function", err)
	}
	if _, err := r.PNG(t.Context(), svgOf(9, 9, `<image href="a.txt"/>`), Picture{}); err == nil {
		t.Error("a text as an image has no error")
	}
	none := newRenderer(t, Options{})
	for _, element := range []string{`<image href="/etc/hosts"/>`, `<image href="https://example.com/a.png"/>`, `<g filter="url(#f)"><path d="M0 0H9V9z"/></g><filter id="f"><feImage href="a.png"/></filter>`} {
		if _, err := none.PNG(t.Context(), svgOf(9, 9, element), Picture{}); err == nil || !strings.Contains(err.Error(), "Options.Image is not set") {
			t.Errorf("%s: error %v", element, err)
		}
	}
}

// With Trusted, the engine does not see the end of the context, so the error of the function must not hide the cause.
func TestImageFunctionAndCancel(t *testing.T) {
	cause := errors.New("cause")
	for _, trusted := range []bool{false, true} {
		ctx, cancel := context.WithCancelCause(t.Context())
		r := newRenderer(t, Options{Trusted: trusted, Image: func(ctx context.Context, _ string) ([]byte, error) {
			cancel(cause)
			return nil, ctx.Err()
		}})
		if _, err := r.PNG(ctx, svgOf(9, 9, `<image href="a.png"/>`), Picture{}); !errors.Is(err, cause) {
			t.Errorf("trusted %v: error %v, want the cause", trusted, err)
		}
	}
}

// pngHeader is a small file that says it has w x h pixels.
func pngHeader(w, h int) string {
	raw := new(bytes.Buffer)
	raw.WriteString("\x89PNG\r\n\x1a\n")
	head := []byte{byte(w >> 24), byte(w >> 16), byte(w >> 8), byte(w), byte(h >> 24), byte(h >> 16), byte(h >> 8), byte(h), 8, 6, 0, 0, 0}
	chunk(raw, "IHDR", head)
	chunk(raw, "IDAT", []byte{0x78, 0x01})
	chunk(raw, "IEND", nil)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw.Bytes())
}

func TestHostileInput(t *testing.T) {
	r := newRenderer(t, Options{MaxPixels: 1 << 20, MaxSVG: 1 << 20, Fonts: testFonts()})
	zip := func(svg []byte) []byte {
		var out bytes.Buffer
		z := gzip.NewWriter(&out)
		if _, err := z.Write(svg); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	nested := svgOf(9, 9, "")
	for range 12 {
		nested = svgOf(9, 9, `<image width="9" height="9" href="data:image/svg+xml;base64,`+base64.StdEncoding.EncodeToString(nested)+`"/>`)
	}
	if _, err := r.PNG(t.Context(), nested, Picture{}); err != nil {
		t.Errorf("nested svg: %v", err)
	}
	if _, err := r.PNG(t.Context(), zip(svgOf(9, 9, "")), Picture{}); err != nil {
		t.Errorf("svgz: %v", err)
	}
	unlimited := newRenderer(t, Options{MaxSVG: math.MaxInt64})
	if _, err := unlimited.PNG(t.Context(), zip(svgOf(9, 9, "")), Picture{}); err != nil {
		t.Errorf("svgz without a limit: %v", err)
	}
	for name, c := range map[string]struct {
		svg  []byte
		want string
	}{
		"large image":       {svgOf(9, 9, `<image href="`+pngHeader(60000, 60000)+`"/>`), "more than 1048576 pixels"},
		"many images":       {svgOf(9, 9, strings.Repeat(`<image href="`+pngHeader(700, 700)+`"/>`, 3)), "more than 1048576 pixels"},
		"broken image":      {svgOf(9, 9, `<image width="9" height="9" href="`+pngHeader(9, 9)+`"/>`), "cannot decode a PNG image"},
		"unknown image":     {svgOf(9, 9, `<image href="data:image/avif;base64,AAAA"/>`), "not valid or not supported"},
		"large svg":         {svgOf(9, 9, strings.Repeat(" ", 1<<20)), "more than 1048576 bytes"},
		"large svgz":        {zip(svgOf(9, 9, strings.Repeat(" ", 1<<20))), "more than 1048576 bytes"},
		"broken svgz":       {zip(svgOf(9, 9, ""))[:20], "unpack svgz"},
		"entity expansion":  {[]byte(`<!DOCTYPE s [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;&b;&b;&b;&b;&b;&b;"><!ENTITY d "&c;&c;&c;&c;&c;&c;&c;&c;&c;&c;"><!ENTITY e "&d;&d;&d;&d;&d;&d;&d;&d;&d;&d;">]><svg xmlns="http://www.w3.org/2000/svg"><text>&e;&e;&e;&e;&e;&e;</text></svg>`), "read svg"},
		"external entity":   {[]byte(`<!DOCTYPE s [<!ENTITY a SYSTEM "file:///etc/hosts">]><svg xmlns="http://www.w3.org/2000/svg"><text>&a;</text></svg>`), "read svg"},
		"many nested nodes": {svgOf(9, 9, strings.Repeat("<g>", 5000)+strings.Repeat("</g>", 5000)), "gosvg: "},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		_, err := r.PNG(ctx, c.svg, Picture{})
		cancel()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %.200v, want %q", name, err, c.want)
		}
	}
	render(t, r, svgOf(9, 9, ""), Picture{}) // the renderer still works
}

// A picture and its image are in the memory of one worker, so the file must not be decoded for each band.
func TestImageIsDecodedOnce(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3000, 3000))
	seed := uint32(1)
	for i := range img.Pix {
		seed = crc32.Update(seed, crc32.IEEETable, []byte{byte(i)})
		img.Pix[i] = byte(seed) | 0x80
	}
	var file bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&file, img); err != nil {
		t.Fatal(err)
	}
	r := newRenderer(t, Options{Workers: 1, Trusted: true, Image: func(context.Context, string) ([]byte, error) { return file.Bytes(), nil }})
	svg := svgOf(300, 300, `<image href="a" width="300" height="300" image-rendering="pixelated"/>`)
	times := map[int]time.Duration{}
	for _, rows := range []int{300, 3} {
		r.rows = rows
		render(t, r, svg, Picture{}) // starts the engine
		start := time.Now()
		render(t, r, svg, Picture{})
		times[rows] = time.Since(start)
	}
	t.Log(times)
	if times[3] > 10*times[300] {
		t.Errorf("100 bands take %v, one band takes %v", times[3], times[300])
	}
}

func TestSystemFonts(t *testing.T) {
	if os.Getenv("GOSVG_SYSTEM_FONTS") == "" {
		t.Skip("needs the fonts of the computer: set GOSVG_SYSTEM_FONTS to the name of a family")
	}
	r := newRenderer(t, Options{Fonts: Fonts{Dirs: SystemFonts(), Default: os.Getenv("GOSVG_SYSTEM_FONTS")}})
	render(t, r, text("sans-serif", "Hello"), Picture{})
}
