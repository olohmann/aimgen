# aimgen

`aimgen` is a small, stdlib-first Go CLI that turns a **text prompt into image
file(s)** via the Azure AI Foundry images endpoint
(`POST /openai/v1/images/generations`). It ships with an **agent skill** so AI
coding agents (GitHub Copilot, Claude Code, Cursor, Codex, …) can invoke it
automatically whenever you ask them to generate a picture.

This README focuses on **installing aimgen as a skill** in your agent tool
chain. For the original design brief see [`aimgen-plan.md`](aimgen-plan.md).

## How it works

Installing aimgen as a skill has two moving parts:

- **The binary** (`aimgen`) — the tool that actually calls Azure and writes
  PNGs. It must be on your `PATH`.
- **The skill** ([`.agents/skills/aimgen/SKILL.md`](.agents/skills/aimgen/SKILL.md))
  — instructions that teach your agent *when* to reach for aimgen and *how* to
  invoke it. The skill just shells out to the binary.

So the flow is: **install the binary → configure Azure → register the skill.**
Then ask your agent for an image and it runs `aimgen` for you.

## 1. Prerequisites

> **Version note:** The v0.10.0 release overwrites existing outputs without
> warning and does not support `--force`. Until a newer release is published,
> use `go install github.com/olohmann/aimgen@main` or build from a clone to get
> the overwrite protection described below.

### Install the binary

The skill just shells out to an `aimgen` binary on your `PATH`. Pick whichever
install path fits — a **prebuilt release is the quickest and needs no Go
toolchain**, which makes it the easiest option when you only want the skill.

**Option A — Download a prebuilt release (no Go required).** Grab the archive for
your OS/arch from the [latest release](https://github.com/olohmann/aimgen/releases/latest),
extract it, and put `aimgen` on your `PATH`:

```bash
# macOS / Linux — set OS to "darwin" or "linux" and ARCH to "amd64" or "arm64"
VER=0.10.0 OS=darwin ARCH=arm64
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

Have the GitHub CLI? `gh release download v0.10.0 -R olohmann/aimgen` fetches all
the assets at once.

**Option B — Build with Go (1.27+).** The only external dependency is
[`BurntSushi/toml`](https://github.com/BurntSushi/toml); everything else is
standard library.

```bash
go install github.com/olohmann/aimgen@latest   # -> $GOBIN (or $GOPATH/bin)
aimgen --version                               # verify it's on PATH
```

Prefer building from a clone? See [Build from source](#build-from-source).

### Configure the Azure endpoint and token

Write a commented starter config, then set your resource endpoint:

```bash
aimgen --init-config    # writes ~/.config/aimgen/config.toml
# then edit it: endpoint = "https://YOUR_RESOURCE.services.ai.azure.com"
```

Provide a bearer token at run time (never commit it):

```bash
# Resolve a token into the environment (recommended)
export AZURE_AI_TOKEN="$(az account get-access-token --resource https://ai.azure.com --query accessToken -o tsv)"

# …or let aimgen fetch it lazily on each run
export AZURE_AI_TOKEN_COMMAND="az account get-access-token --resource https://ai.azure.com --query accessToken -o tsv"
```

Token commands run through `sh -c` on macOS/Linux and `cmd.exe /D /S /C` on
Windows; use the corresponding shell's syntax. Local prompt, option, and input
file checks run before authentication. `--timeout` (or `timeout_seconds` in the
config) limits token commands and HTTP requests separately, with a default of
120 seconds each. A timed-out token command is terminated along with its
process tree; cancellation and pipe cleanup may take up to a few extra seconds.

Quick smoke test (outside any agent):

```bash
aimgen -o fox.png "A photograph of a red fox in an autumn forest"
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

The skill triggers, the agent runs `aimgen`, and the written file path(s) are
printed to **stdout** (status and errors go to stderr, so piping stays clean).
If the binary is missing or the token/endpoint is unset, aimgen fails fast with
a clear message and the skill surfaces it to you.

### Edit or refine an existing image

Pass a source image with `--image` to edit it instead of generating from
scratch. aimgen then calls the Foundry **image edits** endpoint:

```bash
# Edit one image
aimgen --image fox.png -o fox_sunset.png "change the lighting to a warm sunset"

# Inpaint a region with a PNG mask (only the transparent area is regenerated)
aimgen --image room.png --mask window_mask.png -o room_edit.png "replace the window with a bookshelf"

# Combine / reference multiple inputs (repeat --image)
aimgen --image logo.png --image mug.png -o mockup.png "print the logo on the mug"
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

| Setting       | Flag              | Env                      | Default |
|---------------|-------------------|--------------------------|---------|
| Endpoint      | `--endpoint`      | `AIMGEN_ENDPOINT`        | `https://YOUR_RESOURCE.services.ai.azure.com` |
| Token         | `--token`         | `AZURE_AI_TOKEN`         | — (required) |
| Token command | `--token-command` | `AZURE_AI_TOKEN_COMMAND` | — |
| Model         | `--model`         | `AIMGEN_MODEL`           | `gpt-image-2` |
| Size          | `--size`          | —                        | `1024x1024` |
| Output format | `--format`        | —                        | `png` |
| Count         | `-n`              | —                        | `1` |
| Compression   | `--compression`   | —                        | `100` |
| Output path   | `-o` / `--out`    | —                        | `generated_image.<format>` |
| Timeout (s)   | `--timeout`       | —                        | `120` |

Other flags: `--prompt` (alternative to the positional arg), `--prompt-file`
(read the prompt text from a file instead; mutually exclusive with
`--prompt`/positional args), `--image`
(repeatable; edit an existing image), `--mask` (inpainting mask, requires
`--image`), `--force` (overwrite existing outputs), `--quiet` (no spinner),
`--verbose` (redacted request/response summary), `--init-config`, `--version`
(print version and exit), `--help`. With
`-n > 1`, output files become `<stem>_1.png`, `<stem>_2.png`, … The request paths
are configurable in the TOML config via `api_path` (generation) and
`edit_api_path` (edits). Run `aimgen --help` for the authoritative flag list.

The default output extension follows the selected format (`.png`, `.jpeg`, or
`.webp`), including when the format comes from the config file. Explicit `-o` or
`--out` paths are used unchanged. Expected output paths are checked before
authentication and the API request, and actual paths are checked again before
writing. Pass `--force` to overwrite existing files. Numeric config values
preserve explicit zero:
`output_compression = 0` is valid, while `n = 0` and `timeout_seconds = 0` are
usage errors. Compression must be 0–100; count and timeout must be positive.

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
