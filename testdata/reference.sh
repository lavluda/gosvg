#!/bin/sh
# Draws ref/*.png with the resvg program 0.51.0: cargo install resvg --version 0.51.0 --locked
set -eu
cd "$(dirname "$0")"
for f in svg/*.svg; do
  resvg --skip-system-fonts --use-fonts-dir fonts --font-family "Noto Sans" --serif-family "Noto Sans" \
    --sans-serif-family "Noto Sans" --zoom 2 "$f" "ref/$(basename "$f" .svg).png"
done
