# gosvg

[![CI](https://github.com/lavluda/gosvg/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/lavluda/gosvg/actions/workflows/test.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/lavluda/gosvg.svg)](https://pkg.go.dev/github.com/lavluda/gosvg)
[![Version](https://img.shields.io/github/v/tag/lavluda/gosvg?label=version&sort=semver)](https://github.com/lavluda/gosvg/tags)
[![Go version](https://img.shields.io/github/go-mod/go-version/lavluda/gosvg)](https://github.com/lavluda/gosvg/blob/main/go.mod)
[![License](https://img.shields.io/github/license/lavluda/gosvg)](https://github.com/lavluda/gosvg/blob/main/LICENSE)
[![Open issues](https://img.shields.io/github/issues/lavluda/gosvg)](https://github.com/lavluda/gosvg/issues)

**Draw an SVG as a PNG, a JPEG or an `image.Image` in Go. No cgo, no other program.**

[Install](#install) · [Quick start](#quick-start) · [Size and look](#size-and-look) · [Text](#text) · [Images](#images) · [Limits](#limits) · [Not supported](#not-supported) · [License](#license)

The renderer is [resvg](https://github.com/linebender/resvg) 0.51, compiled to
WebAssembly with SIMD and run by [wazero](https://github.com/tetratelabs/wazero).
It draws static SVG 1.1 and most of SVG 2: text, images, filters, masks, patterns.
It draws a picture in horizontal bands, many at the same time. So a picture of
7500 x 7500 pixels uses all processors, and about 330 MB of memory with 4 workers.

## Install

```sh
go get github.com/lavluda/gosvg
```

Requires Go 1.27 or later.

## Quick start

```go
r := gosvg.New(gosvg.Options{}) // one for the program, for all goroutines
defer r.Close()

png, err := r.PNG(ctx, svg, gosvg.Picture{DPI: 300})
jpg, err := r.JPEG(ctx, svg, gosvg.Picture{Width: 800}, 90)
img, err := r.Image(ctx, svg, gosvg.Picture{Scale: 2, Crop: image.Rect(0, 0, 256, 256)})
size, err := r.Size(ctx, svg, gosvg.Picture{Scale: 2})
```

The input can be an SVG or an SVGZ.

## Size and look

| Field of `Picture` | Meaning |
| --- | --- |
| `DPI` | Size of the SVG x DPI / 96, as in Inkscape |
| `Scale` | Pixels for each unit |
| `Width`, `Height` | Size in pixels. With both, the largest picture that fits |
| `Crop` | The part to draw, in pixels of the whole picture |
| `Background` | Colour behind the SVG. Default: transparent, and white for a JPEG |
| `WhiteTransparent` | Transparent pixels are white and not black |

Set the size in one way only. Without a size, one unit is one pixel.

## Text

The library contains no fonts and does not look for them. Give them:

```go
r := gosvg.New(gosvg.Options{Fonts: gosvg.Fonts{
	Files:   [][]byte{inter},                 // TrueType or OpenType files
	Dirs:    []fs.FS{os.DirFS("fonts")},      // or folders
	Default: "Inter",                         // for an unknown family
}})
```

For the fonts of the computer, set `Dirs: gosvg.SystemFonts()`. The first text then
reads all of them, which can take a second or more.

Text without a font, and a character that no font has, are errors. Right-to-left
and complex scripts work. If a text mixes scripts from different fonts, put each
script in its own `<tspan>` with its own `font-family`. Without it, the error
"cannot mix fonts" is possible.

## Images

PNG, JPEG, GIF (first frame), WebP and SVG images in `data:` URLs work without a
setting. For any other `href`, gosvg calls your function:

```go
gosvg.Options{Image: func(ctx context.Context, href string) ([]byte, error) {
	return assets.ReadFile(path.Base(href)) // check href: it comes from the SVG
}}
```

Without the function, such an image is an error. An SVG that is used as an image
cannot load files, as the SVG standard says.

## Limits

| Field of `Options` | Meaning | Default |
| --- | --- | --- |
| `Workers` | Bands drawn at the same time, for all pictures together | `GOMAXPROCS` |
| `MemoryLimit` | Bytes that one worker can use to draw | 512 MiB |
| `MaxSVG` | Bytes of an SVG, after unpacking | 64 MiB |
| `MaxPixels` | Pixels of all images in one SVG | 50 million |
| `Trusted` | Half the processor time, only for SVG files of your own program | off |

A picture has at most 32767 pixels on one side. The first picture starts the
engine, which takes 0.2 to 0.5 seconds.

## SVG files from other people

Some small SVG files keep a renderer busy for a very long time. Do not set
`Trusted` for them, and give each call a context with a timeout. The engine has no
access to files or to the network.

The SVG also sets the size of the picture. `Image` and `JPEG` need 4 bytes for each pixel, which is up to 4 GB.
Set `Width` and `Height`, or call `Size` first.

## Exactness

The number of bands and the processor (amd64 or arm64) do not change the picture,
and a crop has the same pixels as the whole picture. All are byte for byte equal in
the tests, also for curves, thin lines, dashes, text and filters. The test `go test
-run Bands` checks this on random SVG files, and with `RESVG` set to the resvg
program it checks the picture against it.

In the tests, the picture differs from the one of the resvg program by at most 1 of 255
(rounding), and by at most 4 in JPEG and WebP images.
This holds when the size of the picture is a whole number of pixels. If it is not, gosvg
rounds it and fills it, as Inkscape does, so the edges of shapes differ from resvg.

## Not supported

- Animation, scripts, and fonts in `@font-face`
- Creating or changing an SVG
- WebP and AVIF as output

## Development

`engine/build.sh` builds `engine.wasm` in a container. The same source gives the same
bytes. `engine/resvg` and `engine/tiny-skia` are changed copies: see their
`CHANGES.md`.
`testdata/reference.sh` draws the reference pictures with the resvg program.

```sh
go test ./...
go test -run xxx -fuzz FuzzRender -fuzztime 1m
go test -run xxx -fuzz FuzzBands -fuzztime 1m
```

## Contributing

Bug reports and pull requests are welcome. For a large change, please
[open an issue](https://github.com/lavluda/gosvg/issues) first. Run `go test ./...` before you send a pull request.

## License

[MIT](https://github.com/lavluda/gosvg/blob/main/LICENSE). `engine.wasm` contains Rust crates under permissive licences: see
`THIRD_PARTY_LICENSES`. wazero has the Apache-2.0 licence. The test fonts are subsets of
Noto Sans under the SIL Open Font License: see `testdata/fonts/OFL.txt`.
