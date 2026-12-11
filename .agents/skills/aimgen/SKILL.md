---
name: aimgen
description: >-
  Generate and edit images with Microsoft MAI-Image-2.7. Use this whenever the
  user wants to generate, create, render, draw, make, or produce an image,
  picture, photo, illustration, icon, logo, sticker, or artwork — even if they
  don't name `aimgen`. Especially use it for assets with a TRANSPARENT
  BACKGROUND (alpha channel, RGBA PNG, cutout, "no background", "freigestellt",
  "Freisteller", "transparenter Hintergrund") and for visuals that go onto
  slides, decks, presentations ("Folien"), documents, or websites, where images
  are placed over other content. Also use it to edit, refine, modify, or iterate
  on an existing image, and to combine up to 5 reference images ("put the logo
  from image 2 on the mug in image 1").
  Do NOT use it to caption/classify/analyze an image, to search the web for
  existing images, or to generate non-image assets (text, audio, video, 3D).
allowed-tools: [Bash]
license: MIT
---

# aimgen — MAI-Image-2.7 generation, transparent assets & edits

`aimgen` calls Microsoft MAI-Image-2.7 on Azure AI Foundry and writes **PNG**
files. Written **file paths go to stdout** (one per line); status, warnings and
errors go to stderr. Always pass `--quiet` in agent sessions.

```bash
aimgen --quiet [flags] "<prompt>"
```

If the CLI is missing, or an error mentions token, authentication or
configuration, stop and show the error to the user. Don't work around it.

## 1. Transparent assets: the default for slides & decks

**Rule:** anything that will be placed on a slide, a document, a website, or
over another image gets `--transparent`. That covers icons, logos, illustrations,
people/product cutouts, stickers, badges, and decorative elements. The result is
an RGBA PNG with a real alpha channel. It drops onto any slide background
without a white box.

Only skip `--transparent` for full-bleed images (backgrounds, photos that fill
the slide, hero images with scenery).

Prompt recipe for clean cutouts:

> `<subject>, <style>, isolated on a transparent background, centered, no drop
> shadow, no ground plane, clean edges, generous padding`

```bash
# Slide icon
aimgen --quiet --transparent -o icon_security.png \
  "shield with a checkmark, flat 3D icon, Microsoft Fluent style, isolated on a transparent background, centered, no drop shadow"

# Illustration for a 16:9 slide, placed over the slide background
aimgen --quiet --transparent --size 2048x1152 -o hero_team.png \
  "isometric illustration of a small team collaborating around a laptop, soft pastel palette, isolated, transparent background, no floor"
```

Sizes:

| Use | `--size` |
|-----|----------|
| Icon, logo, sticker | `1024x1024` (default) |
| Half-slide illustration | `1536x1024` or `1024x1536` |
| 16:9 full-slide visual | `2048x1152` (or `1792x1008`) |

Every side must be ≥ 768 px and the area ≤ 2048×2048. Other aspect ratios work
within those limits (e.g. a `3072x1024` banner).

If aimgen prints `warning: … has no transparent pixels`, the configured
deployment does not support transparency. Retry with `--model MAI-Image-2.7`, or
tell the user. Older MAI deployments (2.6 and earlier) reject `--transparent`
with "Background is not supported".

## 2. Edit mode: refine, change, combine

Pass source images with `--image` to edit instead of generating from scratch:

- **Up to 5 `--image` inputs** (PNG/JPEG/WebP). In the prompt, refer to them by
  upload order as "image 1", "image 2", and so on.
- **No mask.** Name the region to change precisely, and say what to keep:
  "replace only the window on the left wall, keep everything else identical".
- The output keeps the size of the first input image; `--size` is ignored for
  edits.
- **Keep `--transparent` when editing cutouts**, otherwise the alpha channel can
  be lost.
- To iterate over several turns, feed each output back in as the next
  `--image`. aimgen keeps no history.

```bash
# Precise edit of a transparent asset
aimgen --quiet --transparent --image icon.png -o icon_blue.png "make the shield blue, keep everything else identical"

# Combine references
aimgen --quiet --image office.png --image logo.png -o office_branded.png \
  "put the logo from image 2 on the glass wall in image 1"

# Iterate
aimgen --quiet --image a.png -o b.png "make the sky purple"
aimgen --quiet --image b.png -o c.png "add a rainbow over the trees"
```

## 3. Flags

- `--transparent`: RGBA PNG with a transparent background (generation and edits).
- `--image <path>`: edit mode; repeat up to 5×.
- `--size WxH`: generation size (default 1024x1024, or the user's config).
- `-n <int>`: number of variants, sent as parallel requests. Files become
  `<stem>_1.png`, `<stem>_2.png`, …
- `-o, --out <path>`: output path; must end in `.png` (default
  `generated_image.png`). Choose paths that don't exist yet. aimgen refuses to
  overwrite unless you pass `--force`, which you should only do when the user
  allows it.
- `--prompt-file <path>`: read a long or multiline prompt from a file. It can't
  be combined with an inline prompt.
- `--model <deployment>`: MAI deployment (default `MAI-Image-2.7`;
  `MAI-Image-2.7-Flash` is faster and cheaper).
- `--quiet`: no spinner. `--verbose`: redacted request summary for debugging.
- `--timeout <s>`: per request (default 180). One image takes about 20–60 s.
  aimgen retries automatically when the rate limit is hit (HTTP 429).

Run `aimgen --help` for the authoritative list.

## 4. Failure handling

- Exit `1`: usage or config error (bad size, more than 5 images, non-PNG output
  path, missing token). Fix the arguments.
- Exit `2`: API error. `content_safety_violation` means you should rephrase the
  prompt; a retry won't help. `RateLimitReached` persisted after retries, so
  wait a minute or reduce `-n`.
