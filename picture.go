package gosvg

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"math"
	"sync"
	"sync/atomic"
)

// bandPixels is the size of a band.
const bandPixels = 1 << 19

// maxSide is the largest width and height of a picture in pixels.
const maxSide = 32767

// Picture is the size and the look of a picture. The zero value has one pixel for each unit of the SVG and a transparent
// background.
//
// Set the size with DPI, with Scale, or with Width and Height.
type Picture struct {
	// DPI is the resolution, for an SVG with 96 units in an inch.
	DPI float64
	// Scale is the number of pixels for each unit.
	Scale float64
	// Width and Height are the size in pixels. With one of them, the other follows from the shape of the SVG. With both, the
	// picture is the largest one that fits.
	Width, Height int
	// Crop is the part to draw, in pixels of the whole picture. Empty is all of it.
	Crop image.Rectangle
	// Background is the colour behind the SVG. nil is transparent, and white for a JPEG.
	Background color.Color
	// WhiteTransparent gives the fully transparent pixels the colour white. The default is black. A program that ignores
	// the alpha channel, or scales colour and alpha separately, shows this colour.
	WhiteTransparent bool
}

// PNG draws svg and returns the PNG file. When ctx ends, it stops and returns the cause. With Options.Trusted, it first
// completes the bands in work. svg can be compressed with gzip (SVGZ).
func (r *Renderer) PNG(ctx context.Context, svg []byte, p Picture) ([]byte, error) {
	var out pngOutput
	size, err := r.draw(ctx, svg, p, &out)
	if err != nil {
		return nil, err
	}
	return writePNG(size.X, size.Y, out.bands), nil
}

// JPEG draws svg like PNG and returns a JPEG file with the quality 1 to 100. It holds all pixels in memory, 4 bytes for
// each.
func (r *Renderer) JPEG(ctx context.Context, svg []byte, p Picture, quality int) ([]byte, error) {
	if quality < 1 || quality > 100 {
		return nil, fmt.Errorf("gosvg: jpeg quality %d is not 1 to 100", quality)
	}
	if p.Background == nil {
		p.Background = color.White
	}
	if _, _, _, a := p.Background.RGBA(); a != 0xffff {
		return nil, errors.New("gosvg: a jpeg cannot have a transparent background")
	}
	img, err := r.Image(ctx, svg, p)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	// No pixel is transparent, so RGBA is the same as NRGBA. The encoder is fast for RGBA only.
	opaque := &image.RGBA{Pix: img.Pix, Stride: img.Stride, Rect: img.Rect}
	if err := jpeg.Encode(&out, opaque, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("gosvg: write jpeg: %w", err)
	}
	return out.Bytes(), nil
}

// Image draws svg like PNG and returns the pixels, 4 bytes for each.
func (r *Renderer) Image(ctx context.Context, svg []byte, p Picture) (*image.NRGBA, error) {
	var out imageOutput
	size, err := r.draw(ctx, svg, p, &out)
	if err != nil {
		return nil, err
	}
	return &image.NRGBA{Pix: out.pix, Stride: size.X * 4, Rect: image.Rectangle{Max: size}}, nil
}

// Size returns the size of the whole picture in pixels, without drawing it. It does not use p.Crop.
func (r *Renderer) Size(ctx context.Context, svg []byte, p Picture) (image.Point, error) {
	p.Crop = image.Rectangle{}
	j, in, err := r.begin(ctx, svg, p)
	if err != nil {
		return image.Point{}, err
	}
	defer r.active.Done()
	r.release(ctx, in)
	return image.Pt(j.w, j.h), nil
}

func (p Picture) check() error {
	ways := 0
	for name, n := range map[string]float64{"dpi": p.DPI, "scale": p.Scale} {
		if !(n >= 0) || math.IsInf(n, 1) {
			return fmt.Errorf("gosvg: %s %v is not valid", name, n)
		}
		if n > 0 {
			ways++
		}
	}
	if p.Width < 0 || p.Height < 0 {
		return fmt.Errorf("gosvg: size %dx%d is not valid", p.Width, p.Height)
	}
	if p.Width > 0 || p.Height > 0 {
		ways++
	}
	if ways > 1 {
		return errors.New("gosvg: set only one of dpi, scale, and width and height")
	}
	return nil
}

// size is the size in pixels of an SVG with w x h units.
func (p Picture) size(w, h float64) (int, int, error) {
	scale := 1.0
	switch {
	case p.DPI > 0:
		scale = p.DPI / 96
	case p.Scale > 0:
		scale = p.Scale
	case p.Width > 0 && p.Height > 0:
		scale = min(float64(p.Width)/w, float64(p.Height)/h)
	case p.Width > 0:
		scale = float64(p.Width) / w
	case p.Height > 0:
		scale = float64(p.Height) / h
	}
	var side [2]int
	for i, units := range []float64{w, h} {
		px := units*scale + 0.5
		if !(px < maxSide+1) {
			return 0, 0, fmt.Errorf("gosvg: the %s of the picture is more than %d pixels", []string{"width", "height"}[i], maxSide)
		}
		side[i] = max(1, int(px))
	}
	return side[0], side[1], nil
}

// job is one picture in work. Each worker takes the next band until none is left.
type job struct {
	r      *Renderer
	svg    []byte
	images images
	w, h   int             // the whole picture
	part   image.Rectangle // the part to draw
	rows   int             // of a band
	bands  int
	next   atomic.Int64
	clear  uint64 // of each channel of a transparent pixel
	back   uint64 // 0xRRGGBBAA
}

// output takes the bands of a picture, in any order and from many goroutines.
type output interface {
	start(j *job)
	band(in *instance, j *job, i int, pixels []byte) error
}

type pngOutput struct{ bands []band }

func (o *pngOutput) start(j *job) { o.bands = make([]band, j.bands) }

func (o *pngOutput) band(in *instance, j *job, i int, pixels []byte) (err error) {
	o.bands[i], err = in.enc.band(pixels, j.part.Dx(), i == j.bands-1)
	return err
}

type imageOutput struct{ pix []byte }

func (o *imageOutput) start(j *job) { o.pix = make([]byte, j.part.Dx()*j.part.Dy()*4) }

func (o *imageOutput) band(_ *instance, j *job, i int, pixels []byte) error {
	copy(o.pix[i*j.rows*j.part.Dx()*4:], pixels)
	return nil
}

// begin reads svg on a worker. Without an error, the caller releases the worker and calls r.active.Done.
func (r *Renderer) begin(ctx context.Context, svg []byte, p Picture) (_ *job, _ *instance, err error) {
	if err := p.check(); err != nil {
		return nil, nil, err
	}
	if svg, err = r.unpack(svg); err != nil {
		return nil, nil, err
	}
	e, err := r.start()
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			r.active.Done()
		}
	}()
	if err := r.acquire(ctx); err != nil {
		return nil, nil, err
	}
	j := &job{r: r, svg: svg}
	in, err := r.open(ctx, e, j)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			r.release(ctx, in)
		}
	}()
	w, h, err := in.size(ctx)
	if err != nil {
		return nil, nil, err
	}
	if j.w, j.h, err = p.size(w, h); err != nil {
		return nil, nil, err
	}
	whole := image.Rect(0, 0, j.w, j.h)
	if j.part = p.Crop; j.part.Empty() {
		j.part = whole
	}
	if !j.part.In(whole) {
		return nil, nil, fmt.Errorf("gosvg: crop %v is not inside the picture of %dx%d pixels", p.Crop, j.w, j.h)
	}
	j.rows = cmp.Or(r.rows, bandRows(j.part.Dx()))
	j.bands = (j.part.Dy() + j.rows - 1) / j.rows
	if p.WhiteTransparent {
		j.clear = 255
	}
	if p.Background != nil {
		c := color.NRGBAModel.Convert(p.Background).(color.NRGBA)
		j.back = uint64(c.R)<<24 | uint64(c.G)<<16 | uint64(c.B)<<8 | uint64(c.A)
	}
	return j, in, nil
}

func (r *Renderer) draw(ctx context.Context, svg []byte, p Picture, out output) (image.Point, error) {
	j, first, err := r.begin(ctx, svg, p)
	if err != nil {
		return image.Point{}, err
	}
	defer r.active.Done()
	out.start(j)

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	waiting, stopWaiting := context.WithCancel(ctx)
	defer stopWaiting()
	var helpers sync.WaitGroup
	for range min(cap(r.slots), j.bands) - 1 {
		helpers.Go(func() {
			if r.acquire(waiting) != nil {
				return
			}
			in, err := r.open(ctx, r.engine, j)
			if err == nil {
				err = j.work(ctx, in, out)
				r.release(ctx, in)
			}
			if err != nil {
				cancel(err)
			}
		})
	}
	if err := j.work(ctx, first, out); err != nil {
		cancel(err)
	}
	r.release(ctx, first)
	stopWaiting() // no band is left, so a helper without a worker is not needed
	helpers.Wait()
	return j.part.Size(), context.Cause(ctx)
}

// bandRows is the height of a band of about half a million pixels. A higher band needs more memory, and the garbage
// collector of Go cannot stop the program while the engine draws one. A filter that touches two bands is drawn twice.
func bandRows(w int) int { return max(64, bandPixels/w) }

func (j *job) work(ctx context.Context, in *instance, out output) error {
	for {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		i := int(j.next.Add(1)) - 1
		if i >= j.bands {
			return nil
		}
		band := j.part
		band.Min.Y += i * j.rows
		band.Max.Y = min(band.Min.Y+j.rows, j.part.Max.Y)
		pixels, err := in.render(ctx, j, band)
		if err != nil {
			return err
		}
		if err := out.band(in, j, i, pixels); err != nil {
			return err
		}
	}
}

// unpack returns the text of an SVG or an SVGZ.
func (r *Renderer) unpack(svg []byte) ([]byte, error) {
	if bytes.HasPrefix(svg, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(bytes.NewReader(svg))
		if err == nil {
			// One byte more shows that the SVG is too large. For the largest int64, the sum is negative.
			svg, err = io.ReadAll(io.LimitReader(z, max(r.o.MaxSVG, r.o.MaxSVG+1)))
		}
		if err != nil {
			return nil, fmt.Errorf("gosvg: unpack svgz: %w", err)
		}
	}
	if int64(len(svg)) > r.o.MaxSVG {
		return nil, fmt.Errorf("gosvg: the svg has more than %d bytes", r.o.MaxSVG)
	}
	return svg, nil
}
