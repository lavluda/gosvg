//! Selects fonts. An instance knows the names and the characters of all fonts, and loads the files that a text needs.

use crate::{Kind, fetch};
use fontdb::{Database, Family, FaceInfo, ID, Language, Query, Source, Stretch, Style, Weight};
use skrifa::{FontRef, charmap::Charmap};
use std::sync::{Arc, Mutex};
use usvg::{Font, FontData, FontFamily, FontKey, FontResolver, Text};

struct Face {
    id: ID,
    file: u32,
    index: u32,
    /// The first and the last character of each range, sorted.
    chars: Vec<(u32, u32)>,
}

pub struct Index {
    db: Database,
    faces: Vec<Face>,
}

/// Appends the faces of a font file to `out`. Returns their number.
pub fn describe(data: Vec<u8>, file: u32, out: &mut Vec<u8>) -> u32 {
    let data = Arc::new(data);
    let mut db = Database::new();
    db.load_font_source(Source::Binary(data.clone()));
    let mut count = 0;
    for face in db.faces() {
        let Ok(font) = FontRef::from_index(&data, face.index) else { continue };
        let mut chars: Vec<u32> = Charmap::new(&font).mappings().filter(|m| m.1.to_u32() != 0).map(|m| m.0).collect();
        chars.sort_unstable();
        let mut ranges: Vec<(u32, u32)> = Vec::new();
        for c in chars {
            match ranges.last_mut() {
                Some(last) if c <= last.1 + 1 => last.1 = c,
                _ => ranges.push((c, c)),
            }
        }
        let style = match face.style {
            Style::Normal => 0,
            Style::Italic => 1,
            Style::Oblique => 2,
        };
        let head = [file, face.index, style, face.weight.0.into(), face.stretch.to_number().into()];
        head.iter().for_each(|n| put(out, *n));
        put(out, face.families.len() as u32);
        for (name, _) in &face.families {
            put(out, name.len() as u32);
            out.extend(name.as_bytes());
        }
        put(out, ranges.len() as u32);
        for (first, last) in ranges {
            put(out, first);
            put(out, last);
        }
        count += 1;
    }
    count
}

fn put(out: &mut Vec<u8>, n: u32) {
    out.extend(n.to_le_bytes());
}

fn number(data: &mut &[u8]) -> Option<u32> {
    let (n, rest) = data.split_first_chunk()?;
    *data = rest;
    Some(u32::from_le_bytes(*n))
}

impl Index {
    fn read(mut data: &[u8]) -> Self {
        let mut index = Index { db: Database::new(), faces: Vec::new() };
        while index.face(&mut data).is_some() {}
        index
    }

    fn face(&mut self, data: &mut &[u8]) -> Option<()> {
        let (file, index) = (number(data)?, number(data)?);
        let style = [Style::Normal, Style::Italic, Style::Oblique][number(data)? as usize];
        let weight = Weight(number(data)? as u16);
        let stretch = STRETCHES[number(data)? as usize - 1];
        let mut families = Vec::new();
        for _ in 0..number(data)? {
            let len = number(data)? as usize;
            let (name, rest) = data.split_at_checked(len)?;
            families.push((String::from_utf8_lossy(name).into_owned(), Language::English_UnitedStates));
            *data = rest;
        }
        let mut chars = Vec::new();
        for _ in 0..number(data)? {
            chars.push((number(data)?, number(data)?));
        }
        let id = self.db.push_face_info(FaceInfo {
            id: ID::dummy(),
            source: Source::Binary(Arc::new([])),
            index,
            families,
            post_script_name: String::new(),
            style,
            weight,
            stretch,
            monospaced: false,
        });
        self.faces.push(Face { id, file, index, chars });
        Some(())
    }
}

const STRETCHES: [Stretch; 9] = [
    Stretch::UltraCondensed,
    Stretch::ExtraCondensed,
    Stretch::Condensed,
    Stretch::SemiCondensed,
    Stretch::Normal,
    Stretch::SemiExpanded,
    Stretch::Expanded,
    Stretch::ExtraExpanded,
    Stretch::UltraExpanded,
];

impl Face {
    fn has(&self, c: char) -> bool {
        let c = c as u32;
        let i = self.chars.partition_point(|range| range.1 < c);
        self.chars.get(i).is_some_and(|range| range.0 <= c)
    }
}

pub struct Resolver<'a> {
    default: &'a str,
    state: Mutex<(Option<Arc<Index>>, Option<String>)>,
}

impl<'a> Resolver<'a> {
    pub fn new(default: &'a str, index: Option<Arc<Index>>) -> Self {
        Resolver { default, state: Mutex::new((index, None)) }
    }

    /// Keeps the index for the next SVG and returns the first error.
    pub fn finish(self, index: &mut Option<Arc<Index>>) -> Option<String> {
        let state = self.state.into_inner().unwrap();
        *index = state.0;
        state.1
    }

    fn index(&self) -> Option<Arc<Index>> {
        let mut state = self.state.lock().unwrap();
        if state.0.is_none() {
            state.0 = fetch(Kind::Faces, &[]).map(|data| Arc::new(Index::read(&data)));
        }
        state.0.clone()
    }

    fn fail(&self, message: String) {
        self.state.lock().unwrap().1.get_or_insert(message);
    }
}

impl FontResolver for Resolver<'_> {
    fn select_font(&self, font: &Font) -> Option<FontKey> {
        let found = self.index().and_then(|index| {
            // A generic family such as sans-serif is the default font too.
            let mut families: Vec<Family> = (font.families().iter())
                .map(|family| match family {
                    FontFamily::Named(name) => Family::Name(name),
                    _ => Family::Name(self.default),
                })
                .collect();
            families.push(Family::Name(self.default));
            let id = index.db.query(&Query {
                families: &families,
                weight: Weight(font.weight()),
                stretch: font.stretch().into(),
                style: font.style().into(),
            })?;
            index.faces.iter().position(|face| face.id == id)
        });
        if found.is_none() {
            self.fail(format!("no font for the family {}", families(font)));
        }
        found.map(|i| FontKey(i as u64))
    }

    // The same choice as resvg::FontdbResolver.
    fn select_fallback(&self, c: char, _: &Font, used: &[FontKey]) -> Option<FontKey> {
        let index = self.index()?;
        let info = |i: usize| index.db.face(index.faces[i].id);
        let base = info(used.first()?.0 as usize)?;
        (0..index.faces.len())
            .filter(|&i| !used.contains(&FontKey(i as u64)))
            .filter(|&i| {
                info(i).is_some_and(|f| f.style == base.style || f.weight == base.weight || f.stretch == base.stretch)
            })
            .find(|&i| index.faces[i].has(c))
            .map(|i| FontKey(i as u64))
    }

    fn load(&self, key: FontKey) -> Option<FontData> {
        let index = self.index()?;
        let face = index.faces.get(key.0 as usize)?;
        let data = fetch(Kind::Font, &face.file.to_le_bytes());
        if data.is_none() {
            self.fail("cannot load a font".to_string());
        }
        Some(FontData::new(data?, face.index))
    }
}

fn families(font: &Font) -> String {
    font.families().iter().map(|f| f.to_string()).collect::<Vec<_>>().join(", ")
}

/// The error for a text with a character that has no glyph.
pub fn missing(glyph: &str, text: &Text, index: Option<&Index>) -> String {
    let c = glyph.chars().next().unwrap_or('\u{fffd}');
    if index.is_some_and(|index| index.faces.iter().any(|face| face.has(c))) {
        // usvg replaces the font of a whole text, and gives up when the number of glyphs is different.
        return format!("cannot mix fonts for the character {c:?} (U+{:04X}): put it in a tspan with its own font-family", c as u32);
    }
    let font = text.chunks().iter().flat_map(|chunk| chunk.spans()).next().map(|span| families(span.font()));
    format!("no font for the character {c:?} (U+{:04X}) of a text with the family {}", c as u32, font.unwrap_or_default())
}
