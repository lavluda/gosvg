//! The WebAssembly side of gosvg: one parsed SVG per instance, drawn in parts.

mod fonts;
mod images;

use resvg::tiny_skia::{Color, IntRect, IntSize, PixmapMut, Transform};
use std::cell::RefCell;
use std::sync::Arc;
use usvg::{Group, ImageKind, Node, Options, Resolvers, Tree, roxmltree};

#[derive(Default)]
struct State {
    input: Vec<u8>,
    output: Vec<u8>,
    tree: Option<Tree>,
    band: Vec<u8>,
    fonts: Option<Arc<fonts::Index>>,
}

thread_local!(static STATE: RefCell<State> = RefCell::default());

fn with<T>(f: impl FnOnce(&mut State) -> T) -> T {
    STATE.with_borrow_mut(f)
}

/// What the host can load.
#[repr(u32)]
enum Kind {
    Faces = 0,
    Font = 1,
    Image = 2,
}

#[link(wasm_import_module = "env")]
unsafe extern "C" {
    /// Prepares data and returns its length, or -1 when the host has an error.
    fn load(kind: u32, name: *const u8, len: usize) -> i64;
    /// Writes the data that `load` prepared.
    fn take(to: *mut u8);
}

fn fetch(kind: Kind, name: &[u8]) -> Option<Vec<u8>> {
    // SAFETY: the host reads `name`, and writes exactly the number of bytes that `load` returned.
    unsafe {
        let len = usize::try_from(load(kind as u32, name.as_ptr(), name.len())).ok()?;
        let mut data = vec![0; len];
        take(data.as_mut_ptr());
        Some(data)
    }
}

/// Returns the address of an input buffer of `len` bytes. The caller writes the SVG or a font there.
#[unsafe(no_mangle)]
pub extern "C" fn input(len: usize) -> *mut u8 {
    with(|s| {
        resvg::clear_images();
        s.tree = None;
        s.input = vec![0; len];
        s.input.as_mut_ptr()
    })
}

/// Writes the faces of the font in the input buffer to the output. Returns the number of faces.
#[unsafe(no_mangle)]
pub extern "C" fn add_font(file: u32) -> u32 {
    with(|s| {
        s.output.clear();
        fonts::describe(std::mem::take(&mut s.input), file, &mut s.output)
    })
}

/// Parses the input buffer. An image that is larger than the rest of `pixels` is an error. Returns 1, or 0 when the output
/// holds the error.
#[unsafe(no_mangle)]
pub extern "C" fn parse(font_len: usize, pixels: u64) -> u32 {
    with(|s| {
        let input = std::mem::take(&mut s.input);
        // The input is the name of the default font and the SVG.
        let (font, svg) = input.split_at(font_len);
        match read(svg, &String::from_utf8_lossy(font), pixels, &mut s.fonts) {
            Ok(tree) => {
                s.tree = Some(tree);
                1
            }
            Err(message) => {
                s.output = message.into_bytes();
                0
            }
        }
    })
}

fn read(svg: &[u8], font: &str, pixels: u64, index: &mut Option<Arc<fonts::Index>>) -> Result<Tree, String> {
    let text = std::str::from_utf8(svg).map_err(|e| e.to_string())?;
    let options = roxmltree::ParsingOptions { allow_dtd: true, ..Default::default() };
    let doc = roxmltree::Document::parse_with_options(text, options).map_err(|e| e.to_string())?;
    let mut options = Options::default();
    if !font.is_empty() {
        options.font_family = font.to_string();
    }
    let fonts = fonts::Resolver::new(font, index.clone());
    let images = images::Limit::new(pixels);
    let resolvers = Resolvers { font: &fonts, image_href: images.resolver() };
    let tree = Tree::from_xmltree(&doc, &options, &resolvers).map_err(|e| e.to_string());
    drop(resolvers);
    // usvg leaves out what it cannot load, so the resolvers keep the first error.
    let failed = fonts.finish(index).or(images.error());
    let tree = tree?;
    match failed.or_else(|| missing_glyph(tree.root(), index.as_deref())) {
        Some(message) => Err(message),
        None => Ok(tree),
    }
}

/// Finds a character that would be drawn as an empty box.
fn missing_glyph(group: &Group, index: Option<&fonts::Index>) -> Option<String> {
    for node in group.children() {
        let mut found = match node {
            Node::Group(g) => missing_glyph(g, index),
            Node::Text(t) => t
                .layouted()
                .iter()
                .flat_map(|span| &span.positioned_glyphs)
                .find(|glyph| glyph.id.0 == 0)
                .map(|glyph| fonts::missing(&glyph.text, t, index)),
            Node::Image(i) => match i.kind() {
                ImageKind::SVG(tree) => missing_glyph(tree.root(), index),
                _ => None,
            },
            Node::Path(_) => None,
        };
        node.subroots(|root| {
            if found.is_none() {
                found = missing_glyph(root, index);
            }
        });
        if found.is_some() {
            return found;
        }
    }
    None
}

#[unsafe(no_mangle)]
pub extern "C" fn output_ptr() -> *const u8 {
    with(|s| s.output.as_ptr())
}

#[unsafe(no_mangle)]
pub extern "C" fn output_len() -> usize {
    with(|s| s.output.len())
}

#[unsafe(no_mangle)]
pub extern "C" fn width() -> f32 {
    with(|s| s.tree.as_ref().map_or(0.0, |t| t.size().width()))
}

#[unsafe(no_mangle)]
pub extern "C" fn height() -> f32 {
    with(|s| s.tree.as_ref().map_or(0.0, |t| t.size().height()))
}

/// Draws the part `x, y, cols, rows` of the picture of `w` x `h` pixels on the colour `background` (0xRRGGBBAA). Returns the
/// address of `cols * rows` RGBA pixels with straight alpha, or 0 when the output holds the error. The colour of a
/// transparent pixel is `clear` in each channel.
#[unsafe(no_mangle)]
#[allow(clippy::too_many_arguments)]
pub extern "C" fn render(w: u32, h: u32, x: u32, y: u32, cols: u32, rows: u32, clear: u32, background: u32) -> *const u8 {
    with(|s| {
        let Some(tree) = &s.tree else { return std::ptr::null() };
        s.band.clear();
        s.band.resize(cols as usize * rows as usize * 4, 0);
        let (size, window) = (IntSize::from_wh(w, h), IntRect::from_xywh(x as i32, y as i32, cols, rows));
        let pixmap = size.zip(window).and_then(|(size, window)| PixmapMut::from_window(&mut s.band, size, window));
        let Some(mut pixmap) = pixmap else { return std::ptr::null() };
        let [r, g, b, a] = background.to_be_bytes();
        if a > 0 {
            pixmap.fill(Color::from_rgba8(r, g, b, a));
        }
        let (sx, sy) = (w as f32 / tree.size().width(), h as f32 / tree.size().height());
        let root = Transform::from_scale(sx, sy);
        resvg::render(tree, root, &mut pixmap);
        if let Some(format) = resvg::take_broken_image() {
            s.output = format!("cannot decode a {format} image").into_bytes();
            return std::ptr::null();
        }
        straight(&mut s.band, clear as u8);
        s.band.as_ptr()
    })
}

fn straight(pixels: &mut [u8], clear: u8) {
    for p in pixels.as_chunks_mut::<4>().0 {
        match p[3] {
            255 => {}
            0 => *p = [clear, clear, clear, 0],
            a => {
                let a = u32::from(a);
                for c in &mut p[..3] {
                    *c = ((u32::from(*c) * 255 + a / 2) / a).min(255) as u8;
                }
            }
        }
    }
}
