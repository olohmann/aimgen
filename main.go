package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Exit codes.
const (
	exitOK       = 0
	exitUsage    = 1
	exitAPIError = 2
)

// usageText is printed for --help and on usage errors.
const usageText = `aimgen - generate and edit images with MAI-Image-2.7 (Microsoft Foundry)

Usage:
  aimgen [flags] <prompt>
  aimgen [flags] --prompt "<prompt>"
  aimgen [flags] --prompt-file prompt.txt
  aimgen [flags] --image input.png [--image ref.png ...] <prompt>

Flags:
  --transparent         Transparent background: RGBA PNG for slides, logos, icons,
                        stickers and cutouts. Works for generation and edits.
  --image string        Edit mode: reference image (PNG/JPEG/WebP). Repeat up to 5x;
                        refer to them in the prompt as "image 1", "image 2", ...
  --size string         Output WIDTHxHEIGHT for generation (default 1024x1024).
                        Each side >= 768 px, area <= 2048x2048.
                        Edits keep the size of the input image.
  -n int                Number of images, sent as parallel requests (default 1)
  -o, --out string      Output PNG path (index suffix added when n>1)
                        Default: generated_image.png
  --force               Overwrite existing output files
  --prompt string       Prompt text (or pass as a positional argument)
  --prompt-file string  Read prompt text from a file instead of a string
                        Cannot be combined with --prompt or positional arguments.
  --model string        MAI model deployment name (env: AIMGEN_MODEL, default MAI-Image-2.7)
  --endpoint string     Foundry resource endpoint (env: AIMGEN_ENDPOINT)
  --token string        Bearer token (env: AZURE_AI_TOKEN)
  --token-command string  Shell command that prints the bearer token (env: AZURE_AI_TOKEN_COMMAND)
  --timeout int         Timeout in seconds for each token command and HTTP request (default 180)
  --config string       Path to config file
  --init-config         Write a commented sample config and exit
  --quiet               Disable the spinner (recommended for agents)
  --verbose             Log request summary (token redacted)
  --version             Print version information and exit
  --help                Show this help

Output is always PNG. Written file paths are printed to stdout, one per line.
With --transparent, aimgen warns on stderr if an output has no transparent pixels.
Rate-limited requests (HTTP 429) are retried after the server's Retry-After delay.

Examples:
  # Transparent slide asset
  aimgen --transparent -o rocket.png "flat 3D rocket icon, isolated, centered, no shadow"
  # Edit, keeping transparency
  aimgen --transparent --image rocket.png -o rocket_blue.png "make the rocket blue"
  # Combine references
  aimgen --image room.png --image lamp.png -o room_lamp.png "place the lamp from image 2 on the desk in image 1"
  # Iterate
  aimgen --image a.png -o b.png "make the sky purple"
  aimgen --image b.png -o c.png "add a rainbow"

Configuration precedence (highest -> lowest):
  CLI flag -> environment variable -> config file -> built-in default
Default config: $XDG_CONFIG_HOME/aimgen/config.toml (~/.config/aimgen/config.toml)
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run executes the CLI and returns an exit code. It is separated from main for
// testability.
func run(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("aimgen", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, usageText) }

	var (
		promptFlag   = fs.String("prompt", "", "")
		promptFile   = fs.String("prompt-file", "", "")
		token        = fs.String("token", "", "")
		tokenCommand = fs.String("token-command", "", "")
		endpoint     = fs.String("endpoint", "", "")
		model        = fs.String("model", "", "")
		size         = fs.String("size", "", "")
		transparent  = fs.Bool("transparent", false, "")
		count        = fs.Int("n", 0, "")
		outLong      = fs.String("out", "", "")
		outShort     = fs.String("o", "", "")
		force        = fs.Bool("force", false, "")
		timeout      = fs.Int("timeout", 0, "")
		configPath   = fs.String("config", "", "")
		initConfig   = fs.Bool("init-config", false, "")
		quiet        = fs.Bool("quiet", false, "")
		verbose      = fs.Bool("verbose", false, "")
		showVersion  = fs.Bool("version", false, "")
		help         = fs.Bool("help", false, "")
	)

	var images stringSlice
	fs.Var(&images, "image", "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stderr, usageText)
			return exitOK
		}
		return exitUsage
	}

	if *help {
		fmt.Fprint(stderr, usageText)
		return exitOK
	}

	if *showVersion {
		fmt.Fprintln(stdout, versionString())
		return exitOK
	}

	// Resolve config file path.
	path := *configPath
	if path == "" {
		p, err := defaultConfigPath()
		if err != nil {
			fmt.Fprintf(stderr, "aimgen: cannot resolve config path: %v\n", err)
			return exitUsage
		}
		path = p
	}

	if *initConfig {
		if err := writeSampleConfig(path); err != nil {
			fmt.Fprintf(stderr, "aimgen: %v\n", err)
			return exitUsage
		}
		fmt.Fprintf(stderr, "Wrote sample config to %s\n", path)
		return exitOK
	}

	flags := stringFlags{
		endpoint:     *endpoint,
		token:        *token,
		tokenCommand: *tokenCommand,
		model:        *model,
		size:         *size,
		count:        *count,
		countSet:     flagSet(fs, "n"),
		transparent:  *transparent,
		transpSet:    flagSet(fs, "transparent"),
		timeout:      *timeout,
		timeoutSet:   flagSet(fs, "timeout"),
	}

	cfg, err := resolveConfig(path, flags, os.Getenv)
	if err != nil {
		fmt.Fprintf(stderr, "aimgen: %v\n", err)
		return exitUsage
	}

	promptFileSet := flagSet(fs, "prompt-file")
	if promptFileSet && (flagSet(fs, "prompt") || len(fs.Args()) > 0) {
		fmt.Fprintln(stderr, "aimgen: --prompt-file cannot be combined with --prompt or positional arguments")
		return exitUsage
	}

	prompt := resolvePrompt(*promptFlag, fs.Args())
	if promptFileSet {
		if *promptFile == "" {
			fmt.Fprintln(stderr, "aimgen: --prompt-file requires a non-empty path")
			return exitUsage
		}
		data, err := os.ReadFile(*promptFile)
		if err != nil {
			fmt.Fprintf(stderr, "aimgen: --prompt-file %v\n", err)
			return exitUsage
		}
		prompt = strings.TrimSpace(string(data))
	}
	if prompt == "" {
		fmt.Fprintln(stderr, "aimgen: a prompt is required (positional argument, --prompt, or --prompt-file)")
		fmt.Fprint(stderr, usageText)
		return exitUsage
	}

	if err := validateConfig(cfg); err != nil {
		fmt.Fprintf(stderr, "aimgen: %v\n", err)
		return exitUsage
	}

	if len(images) > maxEditImages {
		fmt.Fprintf(stderr, "aimgen: at most %d --image inputs are supported\n", maxEditImages)
		return exitUsage
	}
	for _, p := range images {
		if err := checkReadable(p); err != nil {
			fmt.Fprintf(stderr, "aimgen: --image %v\n", err)
			return exitUsage
		}
	}
	editing := len(images) > 0

	outStem := firstNonEmpty(*outShort, *outLong, defaultOutputStem+".png")
	if ext := filepath.Ext(outStem); ext != "" && !strings.EqualFold(ext, ".png") {
		fmt.Fprintf(stderr, "aimgen: output %s: MAI returns PNG; use a .png path\n", outStem)
		return exitUsage
	}
	if !*force {
		if err := checkOutputPaths(outStem, cfg.Count); err != nil {
			fmt.Fprintf(stderr, "aimgen: %v\n", err)
			return exitUsage
		}
	}

	resolvedToken, err := resolveToken(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "aimgen: %v\n", err)
		return exitUsage
	}
	cfg.Token = resolvedToken
	if cfg.Token == "" {
		fmt.Fprintln(stderr, "aimgen: no token provided (use --token, $AZURE_AI_TOKEN, --token-command, or config)")
		return exitUsage
	}

	if *verbose {
		logVerbose(stderr, cfg, prompt, outStem, images)
	}

	ctx := context.Background()

	httpClient := &http.Client{}
	c := newClient(httpClient, cfg)

	label := "Generating image"
	if editing {
		label = "Editing image"
	}
	sp := newSpinner(stderr, label, *quiet)
	sp.Start()
	var results [][]byte
	var genErr error
	if editing {
		results, genErr = c.edit(ctx, prompt, images)
	} else {
		results, genErr = c.generate(ctx, prompt)
	}
	sp.Stop()

	if genErr != nil {
		var ae *apiErr
		if errors.As(genErr, &ae) {
			fmt.Fprintf(stderr, "aimgen: API error: %v\n", ae)
			if *verbose && ae.raw != "" {
				fmt.Fprintf(stderr, "aimgen: raw response: %s\n", ae.raw)
			}
			return exitAPIError
		}
		fmt.Fprintf(stderr, "aimgen: %v\n", genErr)
		return exitAPIError
	}

	paths, err := writeImages(outStem, results, *force)
	if err != nil {
		fmt.Fprintf(stderr, "aimgen: %v\n", err)
		return exitAPIError
	}

	if cfg.Transparent {
		warnIfOpaque(stderr, paths, results, cfg.Model)
	}
	for _, p := range paths {
		fmt.Fprintln(stdout, p)
	}
	return exitOK
}

// stringSlice is a flag.Value that accumulates repeated string flags, allowing
// --image to be passed multiple times.
type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }

func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// checkReadable verifies a path exists and is a regular, openable file.
func checkReadable(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s: is a directory", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	return f.Close()
}

// resolvePrompt picks the prompt from the --prompt flag or positional args.
func resolvePrompt(promptFlag string, args []string) string {
	if promptFlag != "" {
		return promptFlag
	}
	return strings.TrimSpace(strings.Join(args, " "))
}

// flagSet reports whether the named flag was explicitly set on the command line.
func flagSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// warnIfOpaque warns when a transparent background was requested but an output
// has no transparent pixels, e.g. because the deployment is not MAI-Image-2.7.
func warnIfOpaque(stderr *os.File, paths []string, images [][]byte, model string) {
	for i, img := range images {
		ok, err := hasTransparency(img)
		switch {
		case err != nil:
			fmt.Fprintf(stderr, "aimgen: warning: could not verify transparency of %s: %v\n", paths[i], err)
		case !ok:
			fmt.Fprintf(stderr, "aimgen: warning: %s has no transparent pixels; deployment %q may not support transparency (use MAI-Image-2.7 or MAI-Image-2.7-Flash)\n", paths[i], model)
		}
	}
}

// logVerbose prints a redacted request summary to stderr.
func logVerbose(stderr *os.File, cfg Config, prompt, out string, images []string) {
	path, mode := generationPath, "generate"
	if len(images) > 0 {
		path, mode = editPath, "edit"
	}
	fmt.Fprintf(stderr, "aimgen: mode=%s endpoint=%s%s model=%s size=%s n=%d transparent=%t timeout=%ds token=%s out=%s\n",
		mode, strings.TrimRight(cfg.Endpoint, "/"), path, cfg.Model, cfg.Size,
		cfg.Count, cfg.Transparent, cfg.Timeout, redact(cfg.Token), out)
	if len(images) > 0 {
		fmt.Fprintf(stderr, "aimgen: images=%v\n", images)
	}
	fmt.Fprintf(stderr, "aimgen: prompt=%q\n", prompt)
}

// redact masks a token, keeping only a short prefix for identification.
func redact(token string) string {
	if token == "" {
		return "(none)"
	}
	if len(token) <= 6 {
		return "***"
	}
	return token[:4] + "…(redacted)"
}
