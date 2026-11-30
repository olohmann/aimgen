package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// captureRun runs the CLI with a temp HOME/XDG so config lookups are isolated,
// directing stdout/stderr to temp files and returning the exit code plus output.
func captureRun(t *testing.T, args []string, env map[string]string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "xdg"))
	t.Setenv("HOME", dir)
	t.Setenv("AZURE_AI_TOKEN", "")
	t.Setenv("AZURE_AI_TOKEN_COMMAND", "")
	t.Setenv("AIMGEN_ENDPOINT", "")
	t.Setenv("AIMGEN_MODEL", "")
	for k, v := range env {
		t.Setenv(k, v)
	}

	outFile, err := os.CreateTemp(dir, "stdout")
	if err != nil {
		t.Fatal(err)
	}
	errFile, err := os.CreateTemp(dir, "stderr")
	if err != nil {
		t.Fatal(err)
	}

	code := run(args, outFile, errFile)

	outFile.Close()
	errFile.Close()
	out, _ := os.ReadFile(outFile.Name())
	errOut, _ := os.ReadFile(errFile.Name())
	return code, string(out), string(errOut)
}

func TestRunHelp(t *testing.T) {
	code, _, stderr := captureRun(t, []string{"--help"}, nil)
	if code != exitOK {
		t.Errorf("code = %d, want %d", code, exitOK)
	}
	if len(stderr) == 0 {
		t.Error("expected help text on stderr")
	}
}

func TestRunVersion(t *testing.T) {
	code, stdout, _ := captureRun(t, []string{"--version"}, nil)
	if code != exitOK {
		t.Errorf("code = %d, want %d", code, exitOK)
	}
	if !strings.HasPrefix(stdout, "aimgen ") {
		t.Errorf("stdout = %q, want it to start with %q", stdout, "aimgen ")
	}
	if !strings.Contains(stdout, version) {
		t.Errorf("stdout = %q, want it to contain version %q", stdout, version)
	}
}

func TestRunMissingPrompt(t *testing.T) {
	code, _, _ := captureRun(t, []string{"--token", "t"}, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
}

func TestRunMissingToken(t *testing.T) {
	code, _, stderr := captureRun(t, []string{"a prompt"}, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if stderr == "" {
		t.Error("expected error message")
	}
}

func TestRunInitConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	code, _, _ := captureRun(t, []string{"--config", path, "--init-config"}, nil)
	if code != exitOK {
		t.Fatalf("code = %d, want %d", code, exitOK)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("config not written: %v", err)
	}
}

func TestRunSuccess(t *testing.T) {
	pngBytes := []byte("\x89PNG data")
	encoded := base64.StdEncoding.EncodeToString(pngBytes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	outDir := t.TempDir()
	outPath := filepath.Join(outDir, "img.png")
	args := []string{
		"--endpoint", srv.URL,
		"--token", "t",
		"--quiet",
		"-o", outPath,
		"a fox",
	}
	code, stdout, stderr := captureRun(t, args, nil)
	if code != exitOK {
		t.Fatalf("code = %d, want %d (stderr: %s)", code, exitOK, stderr)
	}
	if stdout == "" {
		t.Error("expected output path on stdout")
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("image not written: %v", err)
	}
	if string(data) != string(pngBytes) {
		t.Error("image content mismatch")
	}
}

func TestRunWithTokenCommand(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer cmd-token" {
			t.Errorf("Authorization = %q, want resolved command token", got)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("image"))}},
		})
	}))
	defer srv.Close()
	outPath := filepath.Join(t.TempDir(), "image.png")
	args := []string{"--endpoint", srv.URL, "--token-command", "echo cmd-token", "--quiet", "-o", outPath, "a fox"}
	code, stdout, stderr := captureRun(t, args, nil)
	if code != exitOK || strings.TrimSpace(stdout) != outPath {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRunPromptFile(t *testing.T) {
	for _, editing := range []bool{false, true} {
		name := "generation"
		if editing {
			name = "edit"
		}
		t.Run(name, func(t *testing.T) {
			pngBytes := []byte("\x89PNG data")
			encoded := base64.StdEncoding.EncodeToString(pngBytes)
			wantPrompt := "a fox near a caf\u00e9\n  with autumn leaves"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var prompt string
				wantPath := defaultAPIPath
				if editing {
					wantPath = defaultEditPath
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Errorf("parse edit request: %v", err)
						http.Error(w, "bad multipart", http.StatusBadRequest)
						return
					}
					defer r.MultipartForm.RemoveAll()
					prompt = r.FormValue("prompt")
				} else {
					var request generationRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Errorf("decode generation request: %v", err)
						http.Error(w, "bad JSON", http.StatusBadRequest)
						return
					}
					prompt = request.Prompt
				}
				if prompt != wantPrompt {
					t.Errorf("request prompt = %q, want %q", prompt, wantPrompt)
				}
				if r.URL.Path != wantPath {
					t.Errorf("request path = %q, want %q", r.URL.Path, wantPath)
				}
				json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]string{{"b64_json": encoded}},
				})
			}))
			defer srv.Close()

			dir := t.TempDir()
			promptPath := filepath.Join(dir, "prompt with spaces.txt")
			if err := os.WriteFile(promptPath, []byte("\n "+wantPrompt+"\n\t"), 0o644); err != nil {
				t.Fatal(err)
			}
			outPath := filepath.Join(dir, "img.png")
			args := []string{"--endpoint", srv.URL, "--token", "t", "--quiet", "-o", outPath, "--prompt-file", promptPath}
			if editing {
				inPath := filepath.Join(dir, "input.png")
				if err := os.WriteFile(inPath, pngBytes, 0o644); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--image", inPath)
			}
			code, stdout, stderr := captureRun(t, args, nil)
			if code != exitOK {
				t.Fatalf("code = %d, want %d (stderr: %s)", code, exitOK, stderr)
			}
			if strings.TrimSpace(stdout) != outPath {
				t.Errorf("stdout = %q, want output path %q", stdout, outPath)
			}
			data, err := os.ReadFile(outPath)
			if err != nil || string(data) != string(pngBytes) {
				t.Fatalf("output = %q, err = %v", data, err)
			}
		})
	}
}

func TestRunPromptFileMissing(t *testing.T) {
	code, _, stderr := captureRun(t, []string{"--token", "t", "--prompt-file", "/no/such/prompt.txt"}, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr, "--prompt-file") {
		t.Errorf("expected prompt-file error, got %q", stderr)
	}
}

func TestRunPromptAndPromptFileMutuallyExclusive(t *testing.T) {
	for _, promptArgs := range [][]string{
		{"--prompt", "a fox"},
		{"--prompt", ""},
		{"a fox"},
		{""},
	} {
		t.Run(strings.Join(promptArgs, " "), func(t *testing.T) {
			args := []string{"--token-command", "exit 99", "--prompt-file", "whatever.txt"}
			args = append(args, promptArgs...)
			code, stdout, stderr := captureRun(t, args, nil)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, "cannot be combined") {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

func TestRunInvalidInputBeforeTokenCommand(t *testing.T) {
	dir := t.TempDir()
	emptyPrompt := filepath.Join(dir, "empty.txt")
	blankPrompt := filepath.Join(dir, "blank.txt")
	zeroCount := filepath.Join(dir, "count.toml")
	zeroTimeout := filepath.Join(dir, "timeout.toml")
	for path, content := range map[string]string{
		emptyPrompt: "",
		blankPrompt: " \t\r\n ",
		zeroCount:   "n = 0",
		zeroTimeout: "timeout_seconds = 0",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"missing prompt", nil, "a prompt is required"},
		{"empty prompt path", []string{"--prompt-file", ""}, "non-empty path"},
		{"missing prompt file", []string{"--prompt-file", filepath.Join(dir, "missing.txt")}, "--prompt-file"},
		{"prompt directory", []string{"--prompt-file", dir}, "--prompt-file"},
		{"empty prompt file", []string{"--prompt-file", emptyPrompt}, "a prompt is required"},
		{"blank prompt file", []string{"--prompt-file", blankPrompt}, "a prompt is required"},
		{"zero count flag", []string{"-n", "0", "fox"}, "-n must be"},
		{"zero count config", []string{"--config", zeroCount, "fox"}, "-n must be"},
		{"zero timeout flag", []string{"--timeout", "0", "fox"}, "--timeout must be"},
		{"zero timeout config", []string{"--config", zeroTimeout, "fox"}, "--timeout must be"},
		{"negative timeout", []string{"--timeout", "-1", "fox"}, "--timeout must be"},
		{"invalid compression", []string{"--compression", "101", "fox"}, "--compression must be"},
		{"invalid format", []string{"--format", "gif", "fox"}, "--format must be"},
		{"mask without image", []string{"--mask", "mask.png", "fox"}, "--mask requires"},
		{"missing image", []string{"--image", filepath.Join(dir, "missing.png"), "fox"}, "--image"},
		{"image directory", []string{"--image", dir, "fox"}, "--image"},
		{"missing mask", []string{"--image", emptyPrompt, "--mask", filepath.Join(dir, "missing.png"), "fox"}, "--mask"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"--token-command", "exit 99"}, tt.args...)
			code, stdout, stderr := captureRun(t, args, nil)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, tt.want) || strings.Contains(stderr, "aimgen: token command") {
				t.Fatalf("code = %d, stdout = %q, stderr = %q; want %q before auth", code, stdout, stderr, tt.want)
			}
		})
	}
}

func TestRunOutputFormat(t *testing.T) {
	tests := []struct {
		name   string
		args   []string
		config string
		format string
		names  []string
	}{
		{"default", nil, "", "png", []string{"generated_image.png"}},
		{"jpeg", []string{"--format", "jpeg"}, "", "jpeg", []string{"generated_image.jpeg"}},
		{"webp", []string{"--format", "webp"}, "", "webp", []string{"generated_image.webp"}},
		{"config jpeg", nil, "output_format = \"jpeg\"\noutput_compression = 0", "jpeg", []string{"generated_image.jpeg"}},
		{"multiple", []string{"--format", "webp", "-n", "2"}, "", "webp", []string{"generated_image_1.webp", "generated_image_2.webp"}},
		{"short output", []string{"--format", "jpeg", "-o", "custom.data"}, "", "jpeg", []string{"custom.data"}},
		{"long output", []string{"--format", "webp", "--out", "custom.png"}, "", "webp", []string{"custom.png"}},
		{"short output wins", []string{"--out", "long.png", "-o", "short.png"}, "", "png", []string{"short.png"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("config.toml", []byte(tt.config), 0o644); err != nil {
				t.Fatal(err)
			}
			image := []byte("image data")
			encoded := base64.StdEncoding.EncodeToString(image)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request generationRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					http.Error(w, "bad JSON", http.StatusBadRequest)
					return
				}
				if request.OutputFormat != tt.format || request.N != len(tt.names) {
					t.Errorf("format/count = %s/%d, want %s/%d", request.OutputFormat, request.N, tt.format, len(tt.names))
				}
				if tt.name == "config jpeg" && request.OutputCompression != 0 {
					t.Errorf("compression = %d, want explicit config zero", request.OutputCompression)
				}
				data := make([]map[string]string, len(tt.names))
				for i := range data {
					data[i] = map[string]string{"b64_json": encoded}
				}
				json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer srv.Close()
			args := []string{"--config", "config.toml", "--endpoint", srv.URL, "--token", "t", "--quiet"}
			args = append(args, tt.args...)
			args = append(args, "a fox")
			code, stdout, stderr := captureRun(t, args, nil)
			if code != exitOK || stdout != strings.Join(tt.names, "\n")+"\n" {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			for _, name := range tt.names {
				data, err := os.ReadFile(name)
				if err != nil || string(data) != string(image) {
					t.Errorf("read %s: data = %q, err = %v", name, data, err)
				}
			}
		})
	}
}

func TestRunExistingOutputBeforeAuthentication(t *testing.T) {
	for _, tt := range []struct {
		name       string
		count      int
		collision  int
		tokenFlags []string
	}{
		{"single", 1, 0, []string{"--token", "t"}},
		{"multiple", 2, 1, []string{"--token-command", "exit 99"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := make(chan struct{}, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- struct{}{}
				http.Error(w, "unexpected request", http.StatusInternalServerError)
			}))
			defer srv.Close()

			stem := filepath.Join(t.TempDir(), "out.png")
			names := outputNames(stem, tt.count)
			if err := os.WriteFile(names[tt.collision], []byte("existing"), 0o644); err != nil {
				t.Fatal(err)
			}
			args := []string{"--endpoint", srv.URL, "--quiet", "-o", stem}
			args = append(args, tt.tokenFlags...)
			if tt.count > 1 {
				args = append(args, "-n", "2")
			}
			args = append(args, "a fox")
			code, stdout, stderr := captureRun(t, args, nil)
			if code != exitUsage || stdout != "" || !strings.Contains(stderr, names[tt.collision]) ||
				!strings.Contains(stderr, "--force") || strings.Contains(stderr, "token command") {
				t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
			select {
			case <-requests:
				t.Fatal("API request made for an existing output")
			default:
			}
			if data, err := os.ReadFile(names[tt.collision]); err != nil || string(data) != "existing" {
				t.Fatalf("existing output changed: data = %q, err = %v", data, err)
			}
			if tt.count > 1 {
				if _, err := os.Lstat(names[0]); !os.IsNotExist(err) {
					t.Fatalf("first output should not have been created: %v", err)
				}
			}
		})
	}
}

func TestRunUnexpectedResponseCountCollision(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("image"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}, {"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	stem := filepath.Join(t.TempDir(), "out.png")
	names := outputNames(stem, 2)
	if err := os.WriteFile(names[1], []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--endpoint", srv.URL, "--token", "t", "--quiet", "-o", stem, "a fox"}
	code, stdout, stderr := captureRun(t, args, nil)
	if code != exitAPIError || stdout != "" || !strings.Contains(stderr, names[1]) || !strings.Contains(stderr, "--force") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if _, err := os.Lstat(names[0]); !os.IsNotExist(err) {
		t.Fatalf("first output should not have been created: %v", err)
	}
	if data, err := os.ReadFile(names[1]); err != nil || string(data) != "existing" {
		t.Fatalf("existing output changed: data = %q, err = %v", data, err)
	}
}

func TestRunLargeCountCollision(t *testing.T) {
	dir := t.TempDir()
	stem := filepath.Join(dir, "out.png")
	path := filepath.Join(dir, "out_1.png")
	if err := os.WriteFile(path, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	maxCount := strconv.Itoa(int(^uint(0) >> 1))
	args := []string{"--token-command", "exit 99", "-n", maxCount, "-o", stem, "a fox"}
	code, stdout, stderr := captureRun(t, args, nil)
	if code != exitUsage || stdout != "" || !strings.Contains(stderr, path) || !strings.Contains(stderr, "--force") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
}

func TestRunEditSameOutputRequiresForce(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("edited"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "image.png")
	if err := os.WriteFile(path, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--endpoint", srv.URL, "--token", "t", "--quiet", "--image", path, "-o", path}
	code, stdout, stderr := captureRun(t, append(args, "make it blue"), nil)
	if code != exitUsage || stdout != "" || !strings.Contains(stderr, "--force") {
		t.Fatalf("without force: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("input changed: data = %q, err = %v", data, err)
	}

	code, stdout, stderr = captureRun(t, append(args, "--force", "make it blue"), nil)
	if code != exitOK || strings.TrimSpace(stdout) != path {
		t.Fatalf("with force: code = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "edited" {
		t.Fatalf("forced output: data = %q, err = %v", data, err)
	}
}

func TestRunAPIErrorExitCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"code": "401", "message": "bad token"},
		})
	}))
	defer srv.Close()

	args := []string{"--endpoint", srv.URL, "--token", "bad", "--quiet", "a fox"}
	code, _, stderr := captureRun(t, args, nil)
	if code != exitAPIError {
		t.Errorf("code = %d, want %d", code, exitAPIError)
	}
	if stderr == "" {
		t.Error("expected error message")
	}
}

func TestResolvePrompt(t *testing.T) {
	if got := resolvePrompt("flag prompt", []string{"pos", "arg"}); got != "flag prompt" {
		t.Errorf("got %q, want flag prompt", got)
	}
	if got := resolvePrompt("", []string{"a", "red", "fox"}); got != "a red fox" {
		t.Errorf("got %q, want joined args", got)
	}
	if got := resolvePrompt("", nil); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

func TestRunMaskWithoutImage(t *testing.T) {
	code, _, stderr := captureRun(t, []string{"--token", "t", "--mask", "m.png", "a fox"}, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if stderr == "" {
		t.Error("expected error message")
	}
}

func TestRunMissingImageFile(t *testing.T) {
	code, _, stderr := captureRun(t, []string{"--token", "t", "--image", "/no/such/file.png", "a fox"}, nil)
	if code != exitUsage {
		t.Errorf("code = %d, want %d", code, exitUsage)
	}
	if stderr == "" {
		t.Error("expected error message")
	}
}

func TestRunEditSuccess(t *testing.T) {
	inputBytes := []byte("\x89PNG input")
	outBytes := []byte("\x89PNG edited")
	encoded := base64.StdEncoding.EncodeToString(outBytes)

	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	inPath := filepath.Join(dir, "in.png")
	if err := os.WriteFile(inPath, inputBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "out.png")

	args := []string{
		"--endpoint", srv.URL,
		"--token", "t",
		"--quiet",
		"--image", inPath,
		"-o", outPath,
		"make it blue",
	}
	code, stdout, stderr := captureRun(t, args, nil)
	if code != exitOK {
		t.Fatalf("code = %d, want %d (stderr: %s)", code, exitOK, stderr)
	}
	if gotPath != defaultEditPath {
		t.Errorf("server path = %q, want %q", gotPath, defaultEditPath)
	}
	if stdout == "" {
		t.Error("expected output path on stdout")
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("image not written: %v", err)
	}
	if string(data) != string(outBytes) {
		t.Error("image content mismatch")
	}
}

func TestRedact(t *testing.T) {
	if redact("") != "(none)" {
		t.Error("empty token should redact to (none)")
	}
	if redact("short") != "***" {
		t.Error("short token should be ***")
	}
	got := redact("abcdefghij")
	if got == "abcdefghij" {
		t.Error("token not redacted")
	}
}
