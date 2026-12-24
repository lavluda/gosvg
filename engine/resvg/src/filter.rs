// Copyright 2018 the Resvg Authors
// SPDX-License-Identifier: Apache-2.0 OR MIT

use filtra::cpu;
use filtra::types as ft;

pub fn apply(
    filter: &usvg::filter::Filter,
    ts: tiny_skia::Transform,
    source: &mut tiny_skia::Pixmap,
) {
    let (sx, sy) = ts.get_scale();
    let transform = filtra::Transform::new(sx, sy, ts.tx, ts.ty);

    let (width, height) = (source.width(), source.height());
    let pixmap = cpu::PixmapMut::from_data(source.data_mut(), width, height);
    let mut pool = cpu::BufferPool::new(0);
    filtra::apply(
        filter,
        pixmap,
        &mut pool,
        transform,
        |root, subregion, rect, data| {
            render_image(root, subregion, transform, rect, data);
        },
    );
}

fn render_image(
    root: &usvg::Group,
    subregion: ft::Rect,
    transform: filtra::Transform,
    rect: filtra::IntRect,
    data: &mut [u8],
) {
    // usvg places the content relative to the top-left corner of the subregion.
    let (x, y) = (
        subregion.x * transform.sx + transform.tx,
        subregion.y * transform.sy + transform.ty,
    );
    // `rect` is the part of the subregion that the layer has, so draw it as a window of the subregion.
    let whole = tiny_skia::IntRect::from_ltrb(
        rect.x0.min(x.floor() as i32),
        rect.y0.min(y.floor() as i32),
        (rect.x0 + rect.width() as i32).max((x + subregion.width * transform.sx).ceil() as i32),
        (rect.y0 + rect.height() as i32).max((y + subregion.height * transform.sy).ceil() as i32),
    );
    let Some(whole) = whole else { return };
    let window = tiny_skia::IntRect::from_xywh(
        rect.x0 - whole.x(),
        rect.y0 - whole.y(),
        rect.width(),
        rect.height(),
    );
    let Some(mut target) =
        window.and_then(|w| tiny_skia::PixmapMut::from_window(data, whole.size(), w))
    else {
        return;
    };

    let ts = tiny_skia::Transform::from_row(
        transform.sx,
        0.0,
        0.0,
        transform.sy,
        x - whole.x() as f32,
        y - whole.y() as f32,
    );
    let canvas = whole.size().to_int_rect(0, 0);
    let ctx = crate::render::Context {
        max_bbox: crate::max_filter_bbox(canvas),
        needed_bbox: target.window(),
        whole: canvas,
    };

    crate::render::render_nodes(root, &ctx, ts, &mut target);
}
