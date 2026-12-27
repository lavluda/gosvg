package gosvg

import (
	"context"
	"errors"
	"fmt"
	"image"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// maxIdleMemory is the size of the largest instance that stays for the next picture. The memory of an instance never
// shrinks.
const maxIdleMemory = 64 << 20

// instance is one WebAssembly memory with one parsed SVG.
type instance struct {
	mod    api.Module
	enc    encoder
	broken bool // a call failed, so the state of the memory is not known
}

// acquire waits for a free worker. open or release frees it.
func (r *Renderer) acquire(ctx context.Context) error {
	select {
	case r.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// open parses the SVG of j on the acquired worker. The caller calls release, but not after an error.
func (r *Renderer) open(ctx context.Context, e *engine, j *job) (*instance, error) {
	in, err := r.instance(e)
	if err != nil {
		<-r.slots
		return nil, err
	}
	if err := in.parse(ctx, j); err != nil {
		r.release(ctx, in)
		return nil, err
	}
	return in, nil
}

func (r *Renderer) instance(e *engine) (*instance, error) {
	r.mu.Lock()
	if n := len(r.idle); n > 0 {
		in := r.idle[n-1]
		r.idle = r.idle[:n-1]
		r.mu.Unlock()
		return in, nil
	}
	r.mu.Unlock()
	return e.instance()
}

func (e *engine) instance() (*instance, error) {
	mod, err := e.runtime.InstantiateModule(context.Background(), e.module, wazero.NewModuleConfig().WithName(""))
	if err != nil {
		return nil, fmt.Errorf("gosvg: start worker: %w", err)
	}
	return &instance{mod: mod}, nil
}

func (in *instance) close() {
	_ = in.mod.Close(context.Background()) // the module has no files, so nothing can fail here
}

// release frees the worker. ctx is the context of the last calls.
func (r *Renderer) release(ctx context.Context, in *instance) {
	// wazero can close the module a moment after a call returned, but only when ctx has ended.
	if in.broken || ctx.Err() != nil || in.mod.Memory().Size() > maxIdleMemory {
		in.close()
	} else {
		r.mu.Lock()
		r.idle = append(r.idle, in)
		r.mu.Unlock()
	}
	<-r.slots
}

func (in *instance) call(ctx context.Context, name string, args ...uint64) (uint64, error) {
	out, err := in.mod.ExportedFunction(name).Call(ctx, args...)
	if err != nil {
		in.broken = true
		if ctx.Err() != nil {
			return 0, context.Cause(ctx)
		}
		return 0, fmt.Errorf("gosvg: %s: the engine stopped, probably at the memory limit: %w", name, err)
	}
	return out[0], nil
}

// input copies parts to the input of the engine.
func (in *instance) input(ctx context.Context, parts ...[]byte) error {
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	ptr, err := in.call(ctx, "input", uint64(size))
	if err != nil {
		return err
	}
	for _, p := range parts {
		if !in.mod.Memory().Write(uint32(ptr), p) {
			return errors.New("gosvg: the input does not fit in the memory of the engine")
		}
		ptr += uint64(len(p))
	}
	return nil
}

// output returns the output of the engine. It is valid until the next call.
func (in *instance) output(ctx context.Context) ([]byte, error) {
	ptr, err := in.call(ctx, "output_ptr")
	if err != nil {
		return nil, err
	}
	n, err := in.call(ctx, "output_len")
	if err != nil {
		return nil, err
	}
	out, ok := in.mod.Memory().Read(uint32(ptr), uint32(n))
	if !ok {
		return nil, errors.New("gosvg: the engine returned no output")
	}
	return out, nil
}

func (in *instance) parse(ctx context.Context, j *job) error {
	font := j.r.o.Fonts.Default
	if err := in.input(ctx, []byte(font), j.svg); err != nil {
		return err
	}
	h := &host{job: j}
	ok, err := in.call(context.WithValue(ctx, hostKey{}, h), "parse", uint64(len(font)), uint64(j.r.o.MaxPixels))
	if h.err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return h.err
	}
	if err != nil || ok == 1 {
		return err
	}
	msg, err := in.output(ctx)
	if err != nil {
		return err
	}
	return fmt.Errorf("gosvg: read svg: %s", msg)
}

// size is the size of the picture in units.
func (in *instance) size(ctx context.Context) (w, h float64, err error) {
	width, err := in.call(ctx, "width")
	if err != nil {
		return 0, 0, err
	}
	height, err := in.call(ctx, "height")
	return float64(api.DecodeF32(width)), float64(api.DecodeF32(height)), err
}

// render returns the RGBA pixels of a part. They are in the memory of the engine, valid until the next call.
func (in *instance) render(ctx context.Context, j *job, part image.Rectangle) ([]byte, error) {
	ptr, err := in.call(ctx, "render", uint64(j.w), uint64(j.h), uint64(part.Min.X), uint64(part.Min.Y),
		uint64(part.Dx()), uint64(part.Dy()), j.clear, j.back)
	if err != nil {
		return nil, err
	}
	if ptr == 0 {
		msg, err := in.output(ctx)
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("gosvg: draw: %s", msg)
	}
	pixels, ok := in.mod.Memory().Read(uint32(ptr), uint32(part.Dx()*part.Dy()*4))
	if !ok {
		return nil, errors.New("gosvg: draw: the engine returned no pixels")
	}
	return pixels, nil
}
