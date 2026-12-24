This folder is the crate resvg 0.51.0 without its program, examples and tests. Changes for gosvg:

- `lib.rs`, `render.rs`: `render` can draw a part of a picture: a pixmap with a window (`../tiny-skia/CHANGES.md`). Each layer
  has the size that it has for the whole picture, and a window too. `render_node` is not public: it cannot draw a horizontal
  or vertical line.
- `render.rs`: nodes outside of the part are skipped. Their box has room for the caps of dashes and for miters. A filter gets as many pixels around the part as
  it reads (`reach.rs`), and not 5 times the size of the part. That part starts on the same grid in each part of the picture.
- `path.rs`, `filter.rs`: the limit of a filter inside a pattern or an `feImage` does not depend on the part.
- `image.rs`: a raster image is decoded once and not for each part. A broken image is an error for the caller. A nested SVG uses
  the limits of the outer one.
