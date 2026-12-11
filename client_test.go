package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func testConfig(endpoint string) Config {
	c := defaultConfig()
	c.Endpoint = endpoint
	c.Token = "test-token"
	c.Count = 1
	return c
}

func TestGenerateSuccess(t *testing.T) {
	pngBytes := []byte("\x89PNG fake image bytes")
	encoded := base64.StdEncoding.EncodeToString(pngBytes)

	var gotAuth, gotCT string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		if r.URL.Path != generationPath {
			t.Errorf("path = %q, want %q", r.URL.Path, generationPath)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &gotBody)

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Model = "my-model"
	cfg.Size = "1792x1008"
	c := newClient(srv.Client(), cfg)

	images, err := c.generate(context.Background(), "a fox")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(images) != 1 {
		t.Fatalf("got %d images, want 1", len(images))
	}
	if string(images[0]) != string(pngBytes) {
		t.Errorf("decoded bytes mismatch")
	}
	if gotAuth != "Bearer test-token" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotCT != "application/json" {
		t.Errorf("content-type = %q", gotCT)
	}
	want := map[string]any{"prompt": "a fox", "model": "my-model", "width": 1792.0, "height": 1008.0}
	if len(gotBody) != len(want) {
		t.Errorf("request body = %v, want exactly %v", gotBody, want)
	}
	for k, v := range want {
		if gotBody[k] != v {
			t.Errorf("request %s = %v, want %v", k, gotBody[k], v)
		}
	}
}

func TestGenerateTransparentFanOut(t *testing.T) {
	var mu sync.Mutex
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body generationRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Background != "transparent" {
			t.Errorf("background = %q, want transparent", body.Background)
		}
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte{byte(n)})}},
		})
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Count = 3
	cfg.Transparent = true
	images, err := newClient(srv.Client(), cfg).generate(context.Background(), "a fox")
	if err != nil {
		t.Fatal(err)
	}
	if requests != 3 || len(images) != 3 {
		t.Fatalf("requests = %d, images = %d, want 3 each", requests, len(images))
	}
}

func TestGenerateRetriesRateLimit(t *testing.T) {
	for _, tt := range []struct {
		name      string
		failures  int
		wantErr   bool
		wantCalls int
	}{
		{"recovers", 2, false, 3},
		{"gives up", maxRetries + 1, true, maxRetries + 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if body, _ := io.ReadAll(r.Body); !strings.Contains(string(body), `"prompt":"x"`) {
					t.Errorf("retry body = %q", body)
				}
				if calls <= tt.failures {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(http.StatusTooManyRequests)
					json.NewEncoder(w).Encode(map[string]any{
						"error": map[string]string{"code": "RateLimitReached", "message": "slow down"},
					})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("x"))}},
				})
			}))
			defer srv.Close()

			_, err := newClient(srv.Client(), testConfig(srv.URL)).generate(context.Background(), "x")
			var ae *apiErr
			if gotErr := errors.As(err, &ae) && ae.code == "RateLimitReached"; gotErr != tt.wantErr || (!tt.wantErr && err != nil) {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if calls != tt.wantCalls {
				t.Errorf("calls = %d, want %d", calls, tt.wantCalls)
			}
		})
	}
}

func TestGenerateFanOutError(t *testing.T) {
	var mu sync.Mutex
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		mu.Unlock()
		if n == 2 {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{"code": "content_safety_violation", "message": "blocked"},
			})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("x"))}},
		})
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Count = 3
	_, err := newClient(srv.Client(), cfg).generate(context.Background(), "x")
	var ae *apiErr
	if !errors.As(err, &ae) || ae.code != "content_safety_violation" {
		t.Fatalf("error = %v (%T), want content_safety_violation apiErr", err, err)
	}
}

func TestGenerateAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"code": "401", "message": "invalid token"},
		})
	}))
	defer srv.Close()

	c := newClient(srv.Client(), testConfig(srv.URL))
	_, err := c.generate(context.Background(), "x")
	if err == nil {
		t.Fatal("expected error")
	}
	ae, ok := err.(*apiErr)
	if !ok {
		t.Fatalf("error type = %T, want *apiErr", err)
	}
	if ae.code != "401" || ae.message != "invalid token" {
		t.Errorf("apiErr = %+v", ae)
	}
	if got := ae.Error(); got != "401: invalid token" {
		t.Errorf("Error() = %q", got)
	}
}

func TestGenerateEmptyData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"data": []any{}})
	}))
	defer srv.Close()

	c := newClient(srv.Client(), testConfig(srv.URL))
	if _, err := c.generate(context.Background(), "x"); err == nil {
		t.Fatal("expected error for empty data")
	}
}

func TestGenerateEmptyB64(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": ""}},
		})
	}))
	defer srv.Close()

	c := newClient(srv.Client(), testConfig(srv.URL))
	if _, err := c.generate(context.Background(), "x"); err == nil {
		t.Fatal("expected error for empty b64_json")
	}
}

func TestOutputNames(t *testing.T) {
	tests := []struct {
		stem  string
		count int
		want  []string
	}{
		{"generated_image.png", 1, []string{"generated_image.png"}},
		{"img.png", 2, []string{"img_1.png", "img_2.png"}},
		{"out/pic.jpeg", 3, []string{"out/pic_1.jpeg", "out/pic_2.jpeg", "out/pic_3.jpeg"}},
		{"noext", 2, []string{"noext_1", "noext_2"}},
	}
	for _, tt := range tests {
		got := outputNames(tt.stem, tt.count)
		if len(got) != len(tt.want) {
			t.Errorf("outputNames(%q,%d) len = %d, want %d", tt.stem, tt.count, len(got), len(tt.want))
			continue
		}
		for i := range got {
			if got[i] != tt.want[i] {
				t.Errorf("outputNames(%q,%d)[%d] = %q, want %q", tt.stem, tt.count, i, got[i], tt.want[i])
			}
		}
	}
}

func TestWriteImages(t *testing.T) {
	dir := t.TempDir()
	stem := filepath.Join(dir, "out.png")
	images := [][]byte{[]byte("one"), []byte("two")}

	paths, err := writeImages(stem, images, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(paths) != 2 {
		t.Fatalf("got %d paths, want 2", len(paths))
	}
	for i, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("reading %s: %v", p, err)
		}
		if string(data) != string(images[i]) {
			t.Errorf("file %s content mismatch", p)
		}
	}
}

func TestWriteImagesExistingOutput(t *testing.T) {
	stem := filepath.Join(t.TempDir(), "out.png")
	names := outputNames(stem, 2)
	images := [][]byte{[]byte("one"), []byte("two")}
	if err := os.WriteFile(names[1], []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := writeImages(stem, images, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected overwrite error, got %v", err)
	}
	if _, err := os.Lstat(names[0]); !os.IsNotExist(err) {
		t.Fatalf("first output should not have been created: %v", err)
	}
	if data, err := os.ReadFile(names[1]); err != nil || string(data) != "existing" {
		t.Fatalf("existing output changed: data = %q, err = %v", data, err)
	}

	paths, err := writeImages(stem, images, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != len(images) {
		t.Fatalf("got %d paths, want %d", len(paths), len(images))
	}
	for i, path := range paths {
		if data, err := os.ReadFile(path); err != nil || string(data) != string(images[i]) {
			t.Errorf("forced output %s: data = %q, err = %v", path, data, err)
		}
	}
}

func TestWriteImageCreatedAfterPreflight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.png")
	if err := checkOutputPaths(path, 1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writeImage(path, []byte("new"), false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected exclusive creation to fail, got %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
		t.Fatalf("existing output changed: data = %q, err = %v", data, err)
	}
}

func TestWriteImagesDanglingSymlink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.png")
	target := filepath.Join(dir, "missing.png")
	if err := os.Symlink(target, path); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}

	if _, err := writeImages(path, [][]byte{[]byte("new")}, false); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected symlink collision, got %v", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("symlink changed: %v", err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("symlink target should not have been created: %v", err)
	}
}

func TestParseAPIErrorNonJSON(t *testing.T) {
	err := parseAPIError(500, []byte("internal server error"))
	ae, ok := err.(*apiErr)
	if !ok {
		t.Fatalf("type = %T", err)
	}
	if ae.Error() != "HTTP 500" {
		t.Errorf("Error() = %q, want HTTP 500", ae.Error())
	}
}

func TestContentTypeFor(t *testing.T) {
	tests := map[string]string{
		"a.png":          "image/png",
		"a.PNG":          "image/png",
		"photo.jpg":      "image/jpeg",
		"photo.jpeg":     "image/jpeg",
		"art.webp":       "image/webp",
		"blob":           "application/octet-stream",
		"weird.bmp":      "application/octet-stream",
		"dir/nested.png": "image/png",
	}
	for path, want := range tests {
		if got := contentTypeFor(path); got != want {
			t.Errorf("contentTypeFor(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestEditSuccess(t *testing.T) {
	inputBytes := []byte("\x89PNG source image")
	outBytes := []byte("\x89PNG edited image")
	encoded := base64.StdEncoding.EncodeToString(outBytes)

	dir := t.TempDir()
	imgPath := filepath.Join(dir, "input.png")
	if err := os.WriteFile(imgPath, inputBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	var gotPath, gotCT, gotPrompt, gotModel string
	var gotImage []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
		}
		gotPrompt = r.FormValue("prompt")
		gotModel = r.FormValue("model")
		if fhs := r.MultipartForm.File["image"]; len(fhs) == 1 {
			f, _ := fhs[0].Open()
			gotImage, _ = io.ReadAll(f)
			f.Close()
		} else {
			t.Errorf("image parts = %d, want 1", len(fhs))
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": encoded}},
		})
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Model = "MAI-Image-2.7"
	c := newClient(srv.Client(), cfg)

	images, err := c.edit(context.Background(), "make it blue", []string{imgPath})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(images) != 1 || string(images[0]) != string(outBytes) {
		t.Fatalf("decoded bytes mismatch: %q", images)
	}
	if gotPath != editPath {
		t.Errorf("path = %q, want %q", gotPath, editPath)
	}
	if !strings.HasPrefix(gotCT, "multipart/form-data") {
		t.Errorf("content-type = %q, want multipart/form-data", gotCT)
	}
	if gotPrompt != "make it blue" || gotModel != "MAI-Image-2.7" {
		t.Errorf("prompt=%q model=%q", gotPrompt, gotModel)
	}
	if string(gotImage) != string(inputBytes) {
		t.Errorf("uploaded image bytes mismatch")
	}
}

func TestEditMultipleImagesTransparent(t *testing.T) {
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "a.png"), filepath.Join(dir, "b.png")}
	for i, p := range paths {
		if err := os.WriteFile(p, []byte{byte('a' + i)}, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var mu sync.Mutex
	var form *multipart.Form
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(10 << 20); err != nil {
			t.Errorf("ParseMultipartForm: %v", err)
		}
		mu.Lock()
		form = r.MultipartForm
		requests++
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString([]byte("x"))}},
		})
	}))
	defer srv.Close()

	cfg := testConfig(srv.URL)
	cfg.Count = 2
	cfg.Transparent = true
	if _, err := newClient(srv.Client(), cfg).edit(context.Background(), "combine", paths); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	images := form.File["image"]
	if len(images) != 2 || len(form.File["image[]"]) != 0 {
		t.Fatalf("image parts = %d (image[] = %d), want 2 repeated image fields", len(images), len(form.File["image[]"]))
	}
	for i, fh := range images {
		f, _ := fh.Open()
		data, _ := io.ReadAll(f)
		f.Close()
		if string(data) != string([]byte{byte('a' + i)}) {
			t.Errorf("image %d out of order: %q", i+1, data)
		}
	}
	if got := form.Value["background"]; len(got) != 1 || got[0] != "transparent" {
		t.Errorf("background = %v, want transparent", got)
	}
	if requests != 2 {
		t.Errorf("requests = %d, want 2 (n fans out)", requests)
	}
	for _, k := range []string{"n", "size", "output_format", "output_compression", "mask"} {
		if _, ok := form.Value[k]; ok {
			t.Errorf("unexpected field %q sent to MAI", k)
		}
	}
}

func TestHasTransparency(t *testing.T) {
	if ok, err := hasTransparency(pngWithAlpha(t, 0)); err != nil || !ok {
		t.Errorf("transparent PNG: ok = %v, err = %v", ok, err)
	}
	if ok, err := hasTransparency(pngWithAlpha(t, 255)); err != nil || ok {
		t.Errorf("opaque RGBA PNG: ok = %v, err = %v", ok, err)
	}
	if _, err := hasTransparency([]byte("not a png")); err == nil {
		t.Error("expected decode error")
	}
}

// pngWithAlpha encodes a 2x2 NRGBA PNG whose top-left pixel has the given alpha.
func pngWithAlpha(t *testing.T, alpha uint8) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.Pix[3] = alpha
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEditAPIError(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "input.png")
	if err := os.WriteFile(imgPath, []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"code": "400", "message": "bad image"},
		})
	}))
	defer srv.Close()

	c := newClient(srv.Client(), testConfig(srv.URL))
	_, err := c.edit(context.Background(), "x", []string{imgPath})
	if err == nil {
		t.Fatal("expected error")
	}
	if ae, ok := err.(*apiErr); !ok || ae.code != "400" {
		t.Errorf("error = %v (%T)", err, err)
	}
}
