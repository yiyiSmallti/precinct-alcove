# Bloub Flat assets

These SVG assets are sampled Flat playback frames generated from
`@meowsora/bloub@0.1.3` under the package's MIT license.

The generation input uses `BloubBot` with the supported Flat shapes mapped from
Alcove stonefaces. The avatar menu exposes the mapped Bloub shape and color
choices while retaining Alcove stoneface IDs for backwards-compatible storage.
Native avatar states map as follows:

- `idle-0.svg` through `idle-7.svg` for an idle or sleeping Bot
- `thinking-0.svg` through `thinking-7.svg` for a Bot that is running work
- `notify-0.svg` through `notify-7.svg` for a Bot waiting on the user or reporting a failed run

The native renderer advances the eight frames of the selected state on a
short playback loop, replaces the sampled blue ink with the Bot's existing
stoneface color, and uses the current light or dark paper color for the eye
cutouts. Uploaded avatars keep their existing path and local Agent badges are
still added by Alcove after rendering.

## Plush assets

The `plush/` PNG frames are generated from `@meowsora/bloub@0.1.3`
`PlushBot character="nexo"` with the same idle, thinking and notify timing.
The native renderer uses them through `ui.Bitmap`, so the Plush style stays
native and keeps the same state loop as Flat.
