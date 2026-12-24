package gosvg

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero/api"
)

// Fonts are the fonts for text, in the formats TrueType and OpenType (.ttf, .otf, .ttc, .otc). A text uses the first family
// of its font-family that is here, then Default. For a character that this font does not have, it uses the first font that
// has the character.
//
// Text without a font, or with a character that no font has, is an error.
type Fonts struct {
	// Files are font files.
	Files [][]byte
	// Dirs are folders. gosvg reads all font files in them at the first text, and later only the files that a text needs.
	// A file that is not a valid font is left out.
	Dirs []fs.FS
	// Default is the family for a text without a known family, for example "DejaVu Sans". Generic families such as
	// sans-serif use it too. When it is empty, a text without a known family is an error.
	Default string
}

// SystemFonts returns the font folders of the operating system, for Fonts.Dirs. gosvg uses them only when you do this.
func SystemFonts() []fs.FS {
	home, _ := os.UserHomeDir() // without a home folder, only the shared folders are left
	var dirs []string
	switch runtime.GOOS {
	case "windows":
		dirs = []string{filepath.Join(os.Getenv("SYSTEMROOT"), "Fonts"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Microsoft", "Windows", "Fonts")}
	case "darwin":
		dirs = []string{"/System/Library/Fonts", "/Library/Fonts", filepath.Join(home, "Library", "Fonts")}
	default:
		dirs = []string{"/usr/share/fonts", "/usr/local/share/fonts", filepath.Join(home, ".local", "share", "fonts"), filepath.Join(home, ".fonts")}
	}
	var out []fs.FS
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, os.DirFS(dir))
		}
	}
	return out
}

// fontSet has the names and the characters of all fonts in the form of the engine.
type fontSet struct {
	once  sync.Once
	err   error
	files []func() ([]byte, error)
	faces []byte
}

// loadFonts reads all fonts at the first text.
func (r *Renderer) loadFonts() (*fontSet, error) {
	f := &r.fonts
	f.once.Do(func() { f.err = f.read(r.engine, r.o.Fonts) })
	return f, f.err
}

func (f *fontSet) read(e *engine, fonts Fonts) error {
	// A cancelled picture must not leave the renderer without fonts, so this does not use its context.
	ctx := context.Background()
	in, err := e.instance()
	if err != nil {
		return err
	}
	defer func() { in.close() }()
	add := func(data []byte, load func() ([]byte, error)) error {
		faces, err := in.addFont(ctx, data, len(f.files))
		if err != nil {
			in.close()
			fresh, startErr := e.instance()
			if startErr != nil {
				return startErr
			}
			in = fresh
			return errors.Join(errNoFont, err)
		}
		if faces == nil {
			return errNoFont
		}
		f.files = append(f.files, load)
		f.faces = append(f.faces, faces...)
		return nil
	}
	for i, data := range fonts.Files {
		if err := add(data, func() ([]byte, error) { return data, nil }); err != nil {
			return fmt.Errorf("gosvg: font file %d: %w", i, err)
		}
	}
	for _, dir := range fonts.Dirs {
		err := fs.WalkDir(dir, ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !slices.Contains([]string{".ttf", ".otf", ".ttc", ".otc"}, strings.ToLower(path.Ext(name))) {
				return nil
			}
			data, err := fs.ReadFile(dir, name)
			if errors.Is(err, fs.ErrNotExist) {
				return nil // a link without a target
			}
			if err != nil {
				return err
			}
			err = add(data, sync.OnceValues(func() ([]byte, error) { return fs.ReadFile(dir, name) }))
			if errors.Is(err, errNoFont) {
				return nil
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("gosvg: read fonts: %w", err)
		}
	}
	return nil
}

var errNoFont = errors.New("not a TrueType or OpenType font")

// addFont returns the description of the faces in a font file, or nil when it has none.
func (in *instance) addFont(ctx context.Context, data []byte, file int) ([]byte, error) {
	if err := in.input(ctx, data); err != nil {
		return nil, err
	}
	n, err := in.call(ctx, "add_font", uint64(file))
	if err != nil || n == 0 {
		return nil, err
	}
	return in.output(ctx)
}

// images loads each image of a picture once for all workers.
type images struct {
	mu     sync.Mutex
	loaded map[string]func() ([]byte, error)
}

func (j *job) image(ctx context.Context, href string) ([]byte, error) {
	if j.r.o.Image == nil {
		return nil, fmt.Errorf("gosvg: the image %.100q is not in the svg, and Options.Image is not set", href)
	}
	j.images.mu.Lock()
	load := j.images.loaded[href]
	if load == nil {
		load = sync.OnceValues(func() ([]byte, error) { return j.r.o.Image(ctx, href) })
		if j.images.loaded == nil {
			j.images.loaded = map[string]func() ([]byte, error){}
		}
		j.images.loaded[href] = load
	}
	j.images.mu.Unlock()
	data, err := load()
	if err != nil {
		return nil, fmt.Errorf("gosvg: load the image %.100q: %w", href, err)
	}
	return data, nil
}

type hostKey struct{}

// host answers the engine while it parses an SVG.
type host struct {
	job  *job
	data []byte
	err  error
}

// The kinds of data, as in engine/src/lib.rs.
const (
	loadFaces = iota
	loadFont
	loadImage
)

// hostLoad prepares data for hostTake and returns its length, or -1.
func hostLoad(ctx context.Context, m api.Module, kind, name, n uint32) int64 {
	h := ctx.Value(hostKey{}).(*host)
	data, err := h.load(ctx, m, kind, name, n)
	if err != nil {
		h.err = cmp.Or(h.err, err)
		return -1
	}
	h.data = data
	return int64(len(h.data))
}

func (h *host) load(ctx context.Context, m api.Module, kind, name, n uint32) ([]byte, error) {
	arg, ok := m.Memory().Read(name, n)
	if !ok {
		return nil, errors.New("gosvg: the engine asks for data without a name")
	}
	if kind == loadImage {
		return h.job.image(ctx, string(arg))
	}
	fonts, err := h.job.r.loadFonts()
	if err != nil {
		return nil, err
	}
	if kind == loadFaces {
		return fonts.faces, nil
	}
	data, err := fonts.files[binary.LittleEndian.Uint32(arg)]()
	if err != nil {
		return nil, fmt.Errorf("gosvg: read font: %w", err)
	}
	return data, nil
}

func hostTake(ctx context.Context, m api.Module, to uint32) {
	h := ctx.Value(hostKey{}).(*host)
	m.Memory().Write(to, h.data)
	h.data = nil
}
