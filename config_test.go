package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func noEnv(string) string { return "" }

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestResolveConfigDefaults(t *testing.T) {
	cfg, err := resolveConfig(filepath.Join(t.TempDir(), "missing.toml"), stringFlags{}, noEnv)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Endpoint != defaultEndpoint {
		t.Errorf("endpoint = %q, want default", cfg.Endpoint)
	}
	if cfg.Model != defaultModel {
		t.Errorf("model = %q, want %q", cfg.Model, defaultModel)
	}
	if cfg.Count != defaultCount {
		t.Errorf("count = %d, want %d", cfg.Count, defaultCount)
	}
	if cfg.Transparent {
		t.Error("transparent should default to false")
	}
	if cfg.Timeout != defaultTimeout {
		t.Errorf("timeout = %d, want %d", cfg.Timeout, defaultTimeout)
	}
}

func TestResolveConfigPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	fileContent := `
endpoint = "https://file.example"
model = "file-model"
size = "1536x1024"
n = 2
timeout_seconds = 30
transparent = true
# Keys from older releases are ignored.
output_format = "jpeg"
api_path = "/openai/v1/images/generations"
`
	if err := os.WriteFile(path, []byte(fileContent), 0o644); err != nil {
		t.Fatal(err)
	}

	env := envFrom(map[string]string{
		"AIMGEN_ENDPOINT": "https://env.example",
		"AIMGEN_MODEL":    "env-model",
		"AZURE_AI_TOKEN":  "env-token",
	})

	flags := stringFlags{
		model:    "flag-model",
		count:    5,
		countSet: true,
	}

	cfg, err := resolveConfig(path, flags, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// flag beats env beats file
	if cfg.Model != "flag-model" {
		t.Errorf("model = %q, want flag-model", cfg.Model)
	}
	// env beats file (no flag)
	if cfg.Endpoint != "https://env.example" {
		t.Errorf("endpoint = %q, want env value", cfg.Endpoint)
	}
	// token only from env
	if cfg.Token != "env-token" {
		t.Errorf("token = %q, want env-token", cfg.Token)
	}
	// file value where no env/flag
	if cfg.Size != "1536x1024" {
		t.Errorf("size = %q, want file value", cfg.Size)
	}
	// flag numeric beats file
	if cfg.Count != 5 {
		t.Errorf("count = %d, want 5", cfg.Count)
	}
	// file numeric where no flag
	if cfg.Timeout != 30 {
		t.Errorf("timeout = %d, want 30", cfg.Timeout)
	}
	if !cfg.Transparent {
		t.Error("transparent = false, want file value true")
	}
}

func TestResolveConfigMissingFileIsOK(t *testing.T) {
	_, err := resolveConfig(filepath.Join(t.TempDir(), "nope.toml"), stringFlags{}, noEnv)
	if err != nil {
		t.Fatalf("missing file should not error, got %v", err)
	}
}

func TestResolveConfigInvalidTOML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.toml")
	if err := os.WriteFile(path, []byte("this is = = not toml"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveConfig(path, stringFlags{}, noEnv); err == nil {
		t.Fatal("expected parse error, got nil")
	}
}

func TestResolveConfigNumericValues(t *testing.T) {
	tests := []struct {
		name    string
		content string
		flags   stringFlags
		count   int
		timeout int
	}{
		{"omitted", "", stringFlags{}, defaultCount, defaultTimeout},
		{"zero count", "n = 0", stringFlags{}, 0, defaultTimeout},
		{"zero timeout", "timeout_seconds = 0", stringFlags{}, defaultCount, 0},
		{"flag overrides file zero", "n = 0", stringFlags{count: 3, countSet: true}, 3, defaultTimeout},
		{"flag zero overrides file", "n = 3", stringFlags{count: 0, countSet: true}, 0, defaultTimeout},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.content), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := resolveConfig(path, tt.flags, noEnv)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Count != tt.count || cfg.Timeout != tt.timeout {
				t.Errorf("count/timeout = %d/%d, want %d/%d", cfg.Count, cfg.Timeout, tt.count, tt.timeout)
			}
		})
	}
}

func TestValidateConfig(t *testing.T) {
	tests := []struct {
		name    string
		change  func(*Config)
		wantErr bool
	}{
		{"defaults", func(c *Config) {}, false},
		{"max square", func(c *Config) { c.Size = "2048x2048" }, false},
		{"wide banner", func(c *Config) { c.Size = "3072x1024" }, false},
		{"minimum", func(c *Config) { c.Size = "768x768" }, false},
		{"zero count", func(c *Config) { c.Count = 0 }, true},
		{"side too small", func(c *Config) { c.Size = "512x512" }, true},
		{"area too large", func(c *Config) { c.Size = "2048x2064" }, true},
		{"malformed size", func(c *Config) { c.Size = "large" }, true},
		{"zero timeout", func(c *Config) { c.Timeout = 0 }, true},
		{"negative timeout", func(c *Config) { c.Timeout = -1 }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := defaultConfig()
			tt.change(&cfg)
			if err := validateConfig(cfg); (err != nil) != tt.wantErr {
				t.Errorf("validateConfig() = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestWriteSampleConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.toml")

	if err := writeSampleConfig(path); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("config not written: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("sample config is empty")
	}

	// Refuses to overwrite.
	if err := writeSampleConfig(path); err == nil {
		t.Fatal("expected error overwriting existing config")
	}

	// Sample must be valid and round-trip through the resolver.
	cfg, err := resolveConfig(path, stringFlags{}, noEnv)
	if err != nil {
		t.Fatalf("sample config does not parse: %v", err)
	}
	if cfg.Model != defaultModel {
		t.Errorf("sample model = %q, want %q", cfg.Model, defaultModel)
	}
}

func TestConfigHomeXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/custom/xdg")
	got, err := defaultConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join("/custom/xdg", "aimgen", "config.toml")
	if got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

func TestResolveTokenExplicitWins(t *testing.T) {
	tok, err := resolveToken(Config{Token: "direct", TokenCommand: "echo should-not-run"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "direct" {
		t.Errorf("token = %q, want direct", tok)
	}
}

func TestResolveTokenFromCommand(t *testing.T) {
	tok, err := resolveToken(Config{TokenCommand: "echo cmd-token   ", Timeout: defaultTimeout})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "cmd-token" {
		t.Errorf("token = %q, want cmd-token (trimmed)", tok)
	}
}

func TestResolveTokenNoneSet(t *testing.T) {
	tok, err := resolveToken(Config{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tok != "" {
		t.Errorf("token = %q, want empty", tok)
	}
}

func TestResolveTokenCommandFailure(t *testing.T) {
	if _, err := resolveToken(Config{TokenCommand: "exit 1", Timeout: defaultTimeout}); err == nil {
		t.Fatal("expected error from failing command, got nil")
	}
}

func TestResolveTokenCommandEmptyOutput(t *testing.T) {
	_, err := resolveToken(Config{TokenCommand: "exit 0", Timeout: defaultTimeout})
	if err == nil || !strings.Contains(err.Error(), "produced no output") {
		t.Fatalf("expected empty-output error, got %v", err)
	}
}

func tokenHelperCommand(t *testing.T, mode string) string {
	t.Helper()
	t.Setenv("AIMGEN_TEST_TOKEN_HELPER", mode)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return `"` + executable + `" -test.run=^TestTokenCommandHelperProcess$`
	}
	return "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' -test.run=^TestTokenCommandHelperProcess$"
}

func TestTokenCommandHelperProcess(t *testing.T) {
	switch os.Getenv("AIMGEN_TEST_TOKEN_HELPER") {
	case "":
		return
	case "sleep":
		time.Sleep(30 * time.Second)
	case "delayed marker":
		if err := os.WriteFile(os.Getenv("AIMGEN_TEST_TOKEN_READY"), nil, 0o600); err != nil {
			os.Exit(2)
		}
		time.Sleep(2 * time.Second)
		if err := os.WriteFile(os.Getenv("AIMGEN_TEST_TOKEN_FINISHED"), nil, 0o600); err != nil {
			os.Exit(2)
		}
	case "failure":
		fmt.Fprintln(os.Stderr, "test token command error")
		os.Exit(7)
	case "token":
		fmt.Print(" \tcmd-token\r\n")
	default:
		os.Exit(2)
	}
	os.Exit(0)
}

func TestRunTokenCommand(t *testing.T) {
	t.Run("trimmed output", func(t *testing.T) {
		token, err := runTokenCommand(t.Context(), tokenHelperCommand(t, "token"))
		if err != nil || token != "cmd-token" {
			t.Fatalf("token = %q, err = %v", token, err)
		}
	})
	t.Run("stderr preserved", func(t *testing.T) {
		_, err := runTokenCommand(t.Context(), tokenHelperCommand(t, "failure"))
		if err == nil || !strings.Contains(err.Error(), "test token command error") {
			t.Fatalf("expected stderr in command failure, got %v", err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		token, err := runTokenCommand(ctx, "echo should-not-run")
		if token != "" || !errors.Is(err, context.Canceled) {
			t.Fatalf("token = %q, err = %v; want canceled context", token, err)
		}
	})
}

func TestResolveTokenCommandTimeout(t *testing.T) {
	command := tokenHelperCommand(t, "sleep")
	start := time.Now()
	token, err := resolveToken(Config{TokenCommand: command, Timeout: 1})
	if token != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("token = %q, err = %v; want deadline exceeded", token, err)
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Errorf("token command took %s despite a 1s timeout", elapsed)
	}
}

func TestRunTokenCommandCancelsChildren(t *testing.T) {
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	finished := filepath.Join(dir, "finished")
	t.Setenv("AIMGEN_TEST_TOKEN_READY", ready)
	t.Setenv("AIMGEN_TEST_TOKEN_FINISHED", finished)
	command := tokenHelperCommand(t, "delayed marker")
	// A trailing command keeps the shell alive while its child runs.
	if runtime.GOOS == "windows" {
		command += " & exit 0"
	} else {
		command += "; exit 0"
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runTokenCommand(ctx, command)
		done <- err
	}()

	deadline := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			t.Fatalf("command exited before its child started: %v", err)
		case <-deadline:
			t.Fatal("token command child did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("cancellation did not stop the token command")
	}
	time.Sleep(2100 * time.Millisecond)
	if _, err := os.Stat(finished); !os.IsNotExist(err) {
		t.Fatalf("child continued after cancellation: marker stat = %v", err)
	}
}

func TestResolveConfigTokenCommandPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("token_command = \"echo file-cmd\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// File value applies when no env/flag.
	cfg, err := resolveConfig(path, stringFlags{}, noEnv)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.TokenCommand != "echo file-cmd" {
		t.Errorf("token_command = %q, want file value", cfg.TokenCommand)
	}

	// Env beats file.
	env := envFrom(map[string]string{"AZURE_AI_TOKEN_COMMAND": "echo env-cmd"})
	cfg, err = resolveConfig(path, stringFlags{}, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.TokenCommand != "echo env-cmd" {
		t.Errorf("token_command = %q, want env value", cfg.TokenCommand)
	}

	// Flag beats env.
	cfg, err = resolveConfig(path, stringFlags{tokenCommand: "echo flag-cmd"}, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.TokenCommand != "echo flag-cmd" {
		t.Errorf("token_command = %q, want flag value", cfg.TokenCommand)
	}
}

func TestResolveConfigTransparentFlagOverridesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("transparent = true"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		flags stringFlags
		want  bool
	}{
		{"file value", stringFlags{}, true},
		{"flag false wins", stringFlags{transparent: false, transpSet: true}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := resolveConfig(path, tt.flags, noEnv)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Transparent != tt.want {
				t.Errorf("transparent = %v, want %v", cfg.Transparent, tt.want)
			}
		})
	}
}
