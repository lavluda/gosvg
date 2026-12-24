// Package gosvg draws an SVG as a PNG, a JPEG or an image.Image, without cgo and without another program.
//
// The renderer is resvg, compiled to WebAssembly. It draws a picture in horizontal bands, many at the same time, so a
// large picture needs little memory and uses all processors.
package gosvg

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"runtime"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/experimental"
)

//go:embed engine.wasm
var engineWASM []byte

// The limits of a Renderer when the field in Options is 0.
const (
	DefaultMemoryLimit = 512 << 20
	DefaultMaxSVG      = 64 << 20
	DefaultMaxPixels   = 50_000_000
)

// ErrClosed is the error of a Renderer that is used after Close.
var ErrClosed = errors.New("gosvg: renderer is closed")

// Options are the fonts and the limits of a Renderer. The zero value is ready for use.
type Options struct {
	// Fonts are the fonts for text. Without them, an SVG with text is an error.
	Fonts Fonts
	// Image loads an image that is not in the SVG itself. href is the text in the SVG, so check it before you use it as a path
	// or a URL. Without this function, such an image is an error: gosvg never uses the network or the disk. Many goroutines
	// can call it, once for each href of a picture. It must not use the Renderer.
	Image func(ctx context.Context, href string) ([]byte, error)

	// Workers is how many bands are drawn at the same time, for all pictures together. 0 is GOMAXPROCS.
	Workers int
	// MemoryLimit is the number of bytes that one worker can use to draw. 0 is DefaultMemoryLimit, the maximum is 4 GiB.
	// A picture that needs more fails with an error.
	MemoryLimit int64
	// MaxSVG is the largest size of an SVG in bytes, for an SVGZ after unpacking. 0 is DefaultMaxSVG.
	MaxSVG int64
	// MaxPixels is how many pixels all images in one SVG can have together. 0 is DefaultMaxPixels.
	MaxPixels int64
	// Trusted is for SVG files of your own program only. It halves the processor time, because the engine does not look
	// for the end of the context while it draws a band. A few SVG files keep the engine busy for a very long time, for example
	// a very large circle with short dashes. With Trusted, such a file can block the whole program: the garbage collector
	// of Go waits for the engine.
	Trusted bool
}

// Renderer draws SVG files. It is safe for use by many goroutines.
type Renderer struct {
	o     Options
	slots chan struct{}
	pages uint32
	fonts fontSet
	rows  int // the height of a band in a test

	mu     sync.Mutex
	engine *engine
	idle   []*instance
	closed bool
	active sync.WaitGroup
}

type engine struct {
	runtime wazero.Runtime
	module  wazero.CompiledModule
}

// New returns a Renderer. The engine starts with the first picture, because the start takes a part of a second.
func New(o Options) *Renderer {
	if o.Workers <= 0 {
		o.Workers = runtime.GOMAXPROCS(0)
	}
	if o.MemoryLimit <= 0 {
		o.MemoryLimit = DefaultMemoryLimit
	}
	if o.MaxSVG <= 0 {
		o.MaxSVG = DefaultMaxSVG
	}
	if o.MaxPixels <= 0 {
		o.MaxPixels = DefaultMaxPixels
	}
	return &Renderer{
		o:     o,
		slots: make(chan struct{}, o.Workers),
		pages: uint32(min(max(o.MemoryLimit, 16<<20), 4<<30) >> 16),
	}
}

// Close waits for the pictures in work and frees the engine.
func (r *Renderer) Close() error {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.active.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engine == nil {
		return nil
	}
	e := r.engine
	r.engine, r.idle = nil, nil
	return e.runtime.Close(context.Background())
}

// start returns the engine and counts one picture in work.
func (r *Renderer) start() (*engine, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if r.engine == nil {
		// The engine lives longer than the picture that starts it, so it does not use the context of the caller.
		ctx := experimental.WithCompilationWorkers(context.Background(), r.o.Workers)
		rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
			WithMemoryLimitPages(r.pages).WithCloseOnContextDone(!r.o.Trusted))
		module, err := rt.CompileModule(ctx, engineWASM)
		if err == nil {
			_, err = rt.NewHostModuleBuilder("env").
				NewFunctionBuilder().WithFunc(hostLoad).Export("load").
				NewFunctionBuilder().WithFunc(hostTake).Export("take").
				Instantiate(ctx)
		}
		if err != nil {
			return nil, errors.Join(fmt.Errorf("gosvg: start engine: %w", err), rt.Close(ctx))
		}
		r.engine = &engine{runtime: rt, module: module}
	}
	r.active.Add(1)
	return r.engine, nil
}
