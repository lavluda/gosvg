package gosvg

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testFonts() Fonts {
	return Fonts{Dirs: []fs.FS{os.DirFS("testdata/fonts")}, Default: "Noto Sans"}
}

func readFile(t testing.TB, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func readRef(t *testing.T, name string) *image.NRGBA {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(readFile(t, filepath.Join("testdata", "ref", name+".png"))))
	if err != nil {
		t.Fatal(err)
	}
	return nrgba(img)
}

func nrgba(img image.Image) *image.NRGBA {
	if img, ok := img.(*image.NRGBA); ok {
		return img
	}
	out := image.NewNRGBA(img.Bounds())
	draw.Draw(out, out.Rect, img, out.Rect.Min, draw.Src)
	return out
}

// samePicture compares the premultiplied colours, because the colour of a nearly transparent pixel is not visible.
func samePicture(t *testing.T, name string, got, want *image.NRGBA) {
	t.Helper()
	if got.Rect.Size() != want.Rect.Size() {
		t.Errorf("%s: size %v, want %v", name, got.Rect.Size(), want.Rect.Size())
		return
	}
	size := got.Rect.Size()
	edges, most := 0, 0
	for y := range size.Y {
		for x := range size.X {
			a := got.NRGBAAt(got.Rect.Min.X+x, got.Rect.Min.Y+y)
			b := want.NRGBAAt(want.Rect.Min.X+x, want.Rect.Min.Y+y)
			pre := func(c, alpha uint8) int { return int(c) * int(alpha) / 255 }
			d := 0
			for _, v := range []int{pre(a.R, a.A) - pre(b.R, b.A), pre(a.G, a.A) - pre(b.G, b.A), pre(a.B, a.A) - pre(b.B, b.A), int(a.A) - int(b.A)} {
				d = max(d, v, -v)
			}
			if d > 2 {
				edges++
			}
			most = max(most, d)
		}
	}
	t.Logf("%s: %d of %d pixels differ by more than 2, at most %d", name, edges, size.X*size.Y, most)
	if most > 5 { // the decoders of images round in another way
		t.Errorf("%s: the pictures are different", name)
	}
}

// The references are from the resvg program: see testdata/reference.sh.
func TestSamePictureAsResvg(t *testing.T) {
	files, err := filepath.Glob("testdata/svg/*.svg")
	if err != nil || len(files) < 10 {
		t.Fatal("no files", err)
	}
	r := newRenderer(t, Options{Fonts: testFonts()})
	r.rows = 10000
	bands := newRenderer(t, Options{Fonts: testFonts()})
	bands.rows = 64
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".svg")
		t.Run(name, func(t *testing.T) {
			svg, want := readFile(t, f), readRef(t, name)
			samePicture(t, "one piece", render(t, r, svg, Picture{Scale: 2}), want)
			samePicture(t, "bands of 64 rows", render(t, bands, svg, Picture{Scale: 2}), want)

			size := want.Rect.Size()
			crop := image.Rect(size.X/3, size.Y/4, size.X/3+size.X/2, size.Y/4+size.Y/2)
			samePicture(t, "crop", render(t, r, svg, Picture{Scale: 2, Crop: crop}), want.SubImage(crop).(*image.NRGBA))
			small := image.Rect(size.X/2, size.Y/2, size.X/2+40, size.Y/2+20)
			samePicture(t, "small crop", render(t, r, svg, Picture{Scale: 2, Crop: small}), want.SubImage(small).(*image.NRGBA))
		})
	}
}

func TestSizes(t *testing.T) {
	r := newRenderer(t, Options{})
	svg := svgOf(200, 100, "")
	for _, c := range []struct {
		p    Picture
		want image.Point
	}{
		{Picture{}, image.Pt(200, 100)},
		{Picture{DPI: 144}, image.Pt(300, 150)},
		{Picture{Scale: 0.5}, image.Pt(100, 50)},
		{Picture{Width: 50}, image.Pt(50, 25)},
		{Picture{Height: 300}, image.Pt(600, 300)},
		{Picture{Width: 100, Height: 100}, image.Pt(100, 50)},
		{Picture{Width: 1000, Height: 100}, image.Pt(200, 100)},
	} {
		got, err := r.Size(t.Context(), svg, c.p)
		if err != nil || got != c.want {
			t.Errorf("%+v: size %v and error %v, want %v", c.p, got, err, c.want)
		}
		if got := render(t, r, svg, c.p).Rect.Size(); got != c.want {
			t.Errorf("%+v: picture of %v, want %v", c.p, got, c.want)
		}
	}
}

func TestBackgroundAndFormats(t *testing.T) {
	r := newRenderer(t, Options{})
	svg := svgOf(64, 32, `<path d="M0 0H32V32H0z" fill="#f00" opacity="0.5"/>`)
	blue := color.NRGBA{B: 255, A: 255}
	img, err := r.Image(t.Context(), svg, Picture{Background: blue})
	if err != nil {
		t.Fatal(err)
	}
	if got := img.NRGBAAt(50, 9); got != blue {
		t.Errorf("background %v", got)
	}
	if got := img.NRGBAAt(9, 9); got.R < 126 || got.R > 129 || got.B < 126 || got.B > 129 || got.A != 255 {
		t.Errorf("colour on the background %v", got)
	}
	samePicture(t, "png", render(t, r, svg, Picture{Background: blue}), img)

	raw, err := r.JPEG(t.Context(), svg, Picture{}, 95)
	if err != nil {
		t.Fatal(err)
	}
	photo, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := color.NRGBAModel.Convert(photo.At(50, 9)).(color.NRGBA); got.R < 250 || got.G < 250 || got.B < 250 {
		t.Errorf("a jpeg has the background %v, want white", got)
	}
	if _, err := r.JPEG(t.Context(), svg, Picture{}, 0); err == nil {
		t.Error("quality 0 has no error")
	}
	if _, err := r.JPEG(t.Context(), svg, Picture{Background: color.NRGBA{A: 9}}, 90); err == nil {
		t.Error("a jpeg with a transparent background has no error")
	}
}
