This folder is the crate tiny-skia 0.12.0 without its examples and tests. Changes for gosvg:

- A pixmap or a mask can hold only a part of its pixels, its window (`Pixmap::new_window`, `Pixmap::from_window`,
  `PixmapMut::from_window`, `like`, `window`). All coordinates stay those of the whole pixmap. So paths, clips, shaders and
  tiles are the same for each window, and each pixel gets the value that it has in a pixmap without a window. A pixmap of the
  size of the part cannot do this: tiny-skia cuts a curve at the edge of a pixmap, and a cut curve gets other line segments.
- `pipeline/`: reads and writes of pixels are relative to the window. The blitter drops what is outside.
- `scan/`, `edge.rs`: an edge goes to the first row of the window without drawing the rows above it.
- `painter.rs`, `mask.rs`: a tile outside of the window is skipped.
- `Cargo.toml`: no examples, tests and readme.
