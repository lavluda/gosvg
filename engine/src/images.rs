//! Loads the images of an SVG, with a limit on their size.

use crate::{Kind, fetch};
use std::sync::{Arc, Mutex};
use usvg::{ImageHrefResolver, ImageKind, Options, Resolvers};

pub struct Limit {
    pixels: u64,
    state: Mutex<(u64, Option<String>)>,
}

impl Limit {
    pub fn new(pixels: u64) -> Self {
        Limit { pixels, state: Mutex::new((0, None)) }
    }

    pub fn error(self) -> Option<String> {
        self.state.into_inner().unwrap().1
    }

    fn fail(&self, message: String) -> Option<ImageKind> {
        self.state.lock().unwrap().1.get_or_insert(message);
        None
    }

    pub fn resolver(&self) -> ImageHrefResolver<'_> {
        ImageHrefResolver {
            resolve_data: Box::new(|mime, data, options, resolvers| self.image(mime, data, options, resolvers)),
            resolve_string: Box::new(|href, options, resolvers| match fetch(Kind::Image, href.as_bytes()) {
                // With this type, usvg looks at the data.
                Some(data) => self.image("text/plain", Arc::new(data), options, resolvers),
                None => self.fail(format!("cannot load the image {}", short(href))),
            }),
        }
    }

    fn image(&self, mime: &str, data: Arc<Vec<u8>>, options: &Options, resolvers: &Resolvers) -> Option<ImageKind> {
        // The header has the size, so a decompression bomb is not unpacked.
        if let Ok(size) = imagesize::blob_size(&data) {
            let mut state = self.state.lock().unwrap();
            state.0 = state.0.saturating_add(size.width as u64 * size.height as u64);
            if state.0 > self.pixels {
                let message = format!("the images have more than {} pixels", self.pixels);
                state.1.get_or_insert(message);
                return None;
            }
        }
        match ImageHrefResolver::default_data_resolver()(mime, data, options, resolvers) {
            None => self.fail(format!("an image of the type {} is not valid or not supported", short(mime))),
            kind => kind,
        }
    }
}

fn short(s: &str) -> String {
    match s.char_indices().nth(100) {
        Some((end, _)) => format!("{:?}...", &s[..end]),
        None => format!("{s:?}"),
    }
}
