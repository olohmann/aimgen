# aimgen

`aimgen` is a small, stdlib-first Go CLI for **Microsoft MAI-Image-2.7** on
Azure AI Foundry. It turns a text prompt into PNG files, produces **transparent
(RGBA) assets** for slides, decks and logos, and **edits or combines** up to five
existing images. It ships with an **agent skill** so AI coding agents (GitHub
Copilot, Claude Code, Cursor, Codex, …) invoke it automatically whenever you ask
for a picture, an icon for a slide, or a change to an image.

> **v0.12.0 is MAI-only (breaking).** aimgen now calls the MAI image API
> (`/mai/v1/images/generations` and `/mai/v1/images/edits`). `--format`,
> `--compression` and `--mask` were removed, output is always PNG, and the
> default model is `MAI-Image-2.7`. Old config keys (`output_format`,
> `output_compression`, `api_path`, `edit_api_path`) are ignored.

This README focuses on **installing aimgen as a skill** in your agent tool
chain. For the original design brief see [`aimgen-plan.md`](aimgen-plan.md).

## How it works

Installing aimgen as a skill has two moving parts:

- **The binary** (`aimgen`) — the tool that actually calls MAI-Image-2.7 and
  writes PNGs. It must be on your `PATH`.
- **The skill** ([`.agents/skills/aimgen/SKILL.md`](.agents/skills/aimgen/SKILL.md))
  — instructions that teach your agent *when* to reach for aimgen and *how* to
  invoke it. The skill just shells out to the binary.

So the flow is: **install the binary → configure Azure → register the skill.**
Then ask your agent for an image and it runs `aimgen` for you.

## 1. Prerequisites

> **Version note:** v0.12.0 and later target MAI-Image-2.7. Use v0.11.0 if you
> need the OpenAI-style `gpt-image` endpoints.

### Install the binary

The skill just shells out to an `aimgen` binary on your `PATH`. Pick whichever
install path fits — a **prebuilt release is the quickest and needs no Go
toolchain**, which makes it the easiest option when you only want the skill.

**Option A — Download a prebuilt release (no Go required).** Grab the archive for
your OS/arch from the [latest release](https://github.com/olohmann/aimgen/releases/latest),
extract it, and put `aimgen` on your `PATH`:

```bash
# macOS / Linux — set OS to "darwin" or "linux" and ARCH to "amd64" or "arm64"
VER=0.12.0 OS=darwin ARCH=arm64
curl -sSL -o aimgen.tar.gz \
  "https://github.com/olohmann/aimgen/releases/download/v${VER}/aimgen_${VER}_${OS}_${ARCH}.tar.gz"
tar -xzf aimgen.tar.gz
sudo install "aimgen_${VER}_${OS}_${ARCH}/aimgen" /usr/local/bin/aimgen
aimgen --version
```

On **Windows**, download `aimgen_<ver>_windows_amd64.zip` from the releases page,
unzip it, and move `aimgen.exe` somewhere on your `PATH`. Every release also ships
`checksums.txt` (sha256) so you can verify the download:

```bash
shasum -a 256 -c checksums.txt      # use sha256sum -c on Linux
```

Have the GitHub CLI? `gh release download v0.12.0 -R olohmann/aimgen` fetches all
the assets at once.

**Option B — Build with Go (1.27+).** The only external dependency is
[`BurntSushi/toml`](https://github.com/BurntSushi/toml); everything else is
standard library.

```bash
go install github.com/olohmann/aimgen@latest   # -> $GOBIN (or $GOPATH/bin)
aimgen --version                               # verify it's on PATH
```

Prefer building from a clone? See [Build from source](#build-from-source).

### Deploy MAI-Image-2.7

Deploy the model on your Foundry resource (Global Standard, pay-per-use). In the
Foundry portal, deploy `MAI-Image-2.7`, or use the CLI:

```bash
az cognitiveservices account deployment create \
  --name <ACCOUNT_NAME> --resource-group <RESOURCE_GROUP> \
  --deployment-name MAI-Image-2.7 --model-name MAI-Image-2.7 \
  --model-format Microsoft --model-version 2026-11-02 \
  --sku-name GlobalStandard --sku-capacity 6
```

Capacity is in requests per minute. Capacity 1 allows a single image per
minute; aimgen retries rate-limited requests, but `-n` needs headroom.
`MAI-Image-2.7-Flash` is a faster, cheaper variant; select it with `--model`.

### Configure the Azure endpoint and token

Write a commented starter config, then set your resource endpoint:

```bash
aimgen --init-config    # writes ~/.config/aimgen/config.toml
# then edit it: endpoint = "https://YOUR_RESOURCE.services.ai.azure.com"
```

Provide a bearer token at run time (never commit it):

```bash
# Resolve a token into the environment (recommended)
export AZURE_AI_TOKEN="$(az account get-access-token --resource https://cognitiveservices.azure.com --query accessToken -o tsv)"

# …or let aimgen fetch it lazily on each run
export AZURE_AI_TOKEN_COMMAND="az account get-access-token --resource https://cognitiveservices.azure.com --query accessToken -o tsv"
```

Token commands run through `sh -c` on macOS/Linux and `cmd.exe /D /S /C` on
Windows; use the corresponding shell's syntax. Local prompt, option, and input
file checks run before authentication. `--timeout` (or `timeout_seconds` in the
config) limits token commands and HTTP requests separately, with a default of
180 seconds each. One image typically takes 20–60 seconds. A timed-out token command is terminated along with its
process tree; cancellation and pipe cleanup may take up to a few extra seconds.

Quick smoke test (outside any agent):

```bash
aimgen -o fox.png "A photograph of a red fox in an autumn forest"
aimgen --transparent -o robot.png "a cheerful orange toy robot, flat 3D icon, isolated, no shadow"
```

For a longer or multiline prompt, save the text in a file:

```bash
aimgen --prompt-file prompt.txt -o fox.png
aimgen --image fox.png --prompt-file refinement.txt -o refined.png
```

`--prompt-file` cannot be combined with `--prompt` or positional arguments.
Leading and trailing whitespace is removed; internal line breaks and indentation
are preserved. Missing, unreadable, empty, or whitespace-only prompt files are
usage errors.

## 2. Install the skill — Microsoft APM (Agent Package Manager)

[APM](https://github.com/microsoft/apm) is a dependency manager for AI agents:
declare agent context in `apm.yml`, then `apm install` reproduces it across
every detected harness (Copilot, Claude, Cursor, …).

Install the APM CLI:

```bash
# macOS / Linux
curl -sSL https://aka.ms/apm-unix | sh
# Windows (PowerShell)
irm https://aka.ms/apm-windows | iex
```

Add the aimgen skill to your project. The skill folder ships an `apm.yml`, so
APM installs it as a versioned **HYBRID skill bundle** and pins it in
`apm.lock.yaml`:

```bash
apm install olohmann/aimgen/.agents/skills/aimgen
```

If your project has no harness directory yet (`.github/`, `.claude/`, …), name
a target explicitly (once one exists, APM auto-detects it):

```bash
apm install olohmann/aimgen/.agents/skills/aimgen --target copilot
# targets: copilot | claude | cursor | codex | gemini | windsurf | kiro
```

Or declare it in `apm.yml` and run `apm install`:

```yaml
dependencies:
  apm:
    - olohmann/aimgen/.agents/skills/aimgen
```

The skill lands under `.agents/skills/aimgen/` (plus any harness-specific dirs
APM detects), ready for your agent to discover on the next session.

## 3. Install the skill — Vercel skills (`npx skills`)

The [open agent-skills CLI](https://www.npmjs.com/package/skills)
(`vercel-labs/skills`) installs `SKILL.md` skills into 70+ agents. aimgen
already lives at the CLI's universal path (`.agents/skills/`), so a direct-path
install always works:

```bash
npx skills add https://github.com/olohmann/aimgen/tree/main/.agents/skills/aimgen
```

Handy options:

```bash
npx skills add olohmann/aimgen --list                  # browse skills in the repo
npx skills add olohmann/aimgen -a claude-code -a codex # target specific agents
npx skills add olohmann/aimgen -g                      # install globally (~/…) instead of per-project
```

By default the skill is symlinked (or copied with `--copy`) into each selected
agent's project skills directory — e.g. `.claude/skills/` for Claude Code,
`.agents/skills/` for universal agents; `-g` installs to the user-level
equivalent.

## 4. Use it from your agent

With the binary, token, and skill in place, just ask in natural language:

> "Generate an image of a neon-lit cyberpunk alley in the rain."
>
> "Make me a transparent icon of a shield for slide 3."

The skill triggers, the agent runs `aimgen`, and the written file path(s) are
printed to **stdout** (status and errors go to stderr, so piping stays clean).
If the binary is missing or the token/endpoint is unset, aimgen fails fast with
a clear message and the skill surfaces it to you.

### Transparent assets for slides and decks

`--transparent` returns an RGBA PNG with a real alpha channel. Icons, logos,
cutouts and illustrations drop onto any slide background without a white box.
It works for generation and edits:

```bash
aimgen --transparent -o shield.png \
  "shield with a checkmark, flat 3D icon, isolated on a transparent background, centered, no drop shadow"
aimgen --transparent --size 2048x1152 -o hero.png \
  "isometric illustration of a team around a laptop, pastel palette, isolated, no floor"
```

After writing, aimgen checks each output and warns on stderr if it has no
transparent pixels (for example when `--model` points at an older deployment).
The skill tells agents to use `--transparent` for anything placed on a slide.

### Edit, refine and combine images

Pass source images with `--image` to edit instead of generating. aimgen then
calls the MAI **image edits** endpoint. Up to five inputs are supported; refer
to them in the prompt as "image 1", "image 2", … in upload order. MAI has no
mask input. Describe the region to change and what to keep. The output keeps the
size of the first input.

```bash
# Precise edit
aimgen --image fox.png -o fox_sunset.png "change the lighting to a warm sunset, keep everything else identical"

# Edit a transparent asset and keep the alpha channel
aimgen --transparent --image shield.png -o shield_blue.png "make the shield blue"

# Combine references
aimgen --image mug.png --image logo.png -o mockup.png "print the logo from image 2 on the mug in image 1"
```

**Multi-turn refinement** is stateless — aimgen keeps no conversation history.
To iterate, feed each output back in as the next `--image`:

```bash
aimgen --image fox.png   -o step1.png "make the sky purple"
aimgen --image step1.png -o step2.png "add a rainbow over the trees"
```

Because the agent drives the loop, you can just keep asking ("now make it
darker", "add snow") and the skill chains the calls for you.

## Reference

### Configuration precedence

Highest → lowest: **CLI flag → environment variable → config file → built-in
default.** Default config file: `$XDG_CONFIG_HOME/aimgen/config.toml`
(`~/.config/aimgen/config.toml`); override with `--config <path>`.

| Setting       | Flag              | Env / config key                           | Default |
|---------------|-------------------|--------------------------------------------|---------|
| Endpoint      | `--endpoint`      | `AIMGEN_ENDPOINT` / `endpoint`             | `https://YOUR_RESOURCE.services.ai.azure.com` |
| Token         | `--token`         | `AZURE_AI_TOKEN` / `token`                 | — (required) |
| Token command | `--token-command` | `AZURE_AI_TOKEN_COMMAND` / `token_command` | — |
| Model         | `--model`         | `AIMGEN_MODEL` / `model`                   | `MAI-Image-2.7` |
| Size          | `--size`          | `size`                                     | `1024x1024` |
| Transparent   | `--transparent`   | `transparent`                              | `false` |
| Count         | `-n`              | `n`                                        | `1` |
| Output path   | `-o` / `--out`    | —                                          | `generated_image.png` |
| Timeout (s)   | `--timeout`       | `timeout_seconds`                          | `180` |

Other flags: `--prompt` (alternative to the positional arg), `--prompt-file`
(read the prompt text from a file; mutually exclusive with `--prompt`/positional
args), `--image` (repeatable up to 5; edit mode), `--force` (overwrite existing
outputs), `--quiet` (no spinner), `--verbose` (redacted request summary),
`--init-config`, `--version`, `--help`. Run `aimgen --help` for the
authoritative flag list.

Size is `WIDTHxHEIGHT` with each side ≥ 768 px and an area ≤ 2048×2048; it
applies to generation (edits keep the input size). The MAI API returns one image
per request, so `-n > 1` sends parallel requests and writes `<stem>_1.png`,
`<stem>_2.png`, … Rate-limited requests (HTTP 429) are retried up to three times
after the server's `Retry-After` delay.

Output is always PNG; an explicit `-o` path must end in `.png` (or have no
extension). Expected output paths are checked before authentication and the API
request, and actual paths are checked again before writing. Pass `--force` to
overwrite existing files. `n = 0` and `timeout_seconds = 0` are usage errors.

### Exit codes

| Code | Meaning |
|------|---------|
| `0`  | Success |
| `1`  | Usage / configuration error (missing prompt, missing token, bad config) |
| `2`  | HTTP / API error (non-2xx, empty image data, write failure) |

## Build from source

```bash
git clone https://github.com/olohmann/aimgen.git
cd aimgen
make build      # -> ./bin/aimgen
make install    # -> $GOBIN (or $GOPATH/bin)
```

### Development

```bash
make help     # list targets
make check    # lint + test + build
make cover    # test with coverage summary
make test     # tests only
```
