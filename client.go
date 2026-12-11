package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// generationRequest is the JSON payload sent to the MAI generations endpoint.
type generationRequest struct {
	Model      string `json:"model"`
	Prompt     string `json:"prompt"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Background string `json:"background,omitempty"`
}

// generationResponse is the relevant subset of a successful response.
type generationResponse struct {
	Data []struct {
		B64JSON string `json:"b64_json"`
	} `json:"data"`
}

// apiError is the shape of an Azure/OpenAI error body.
type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// apiErr is an error carrying a parsed API failure; it maps to exit code 2.
type apiErr struct {
	status  int
	code    string
	message string
	raw     string
}

func (e *apiErr) Error() string {
	if e.code != "" && e.message != "" {
		return fmt.Sprintf("%s: %s", e.code, e.message)
	}
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

// client performs image generation requests.
type client struct {
	httpClient *http.Client
	cfg        Config
}

// newClient builds a client from a resolved Config.
func newClient(httpClient *http.Client, cfg Config) *client {
	return &client{httpClient: httpClient, cfg: cfg}
}

// maxParallel caps concurrent generation requests when n > 1.
const maxParallel = 4

// background returns the MAI background value, or "" to omit the field.
func (c *client) background() string {
	if c.cfg.Transparent {
		return "transparent"
	}
	return ""
}

// generate returns cfg.Count images for the prompt.
func (c *client) generate(ctx context.Context, prompt string) ([][]byte, error) {
	width, height, err := parseSize(c.cfg.Size)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(generationRequest{
		Model:      c.cfg.Model,
		Prompt:     prompt,
		Width:      width,
		Height:     height,
		Background: c.background(),
	})
	if err != nil {
		return nil, err
	}
	return c.fanOut(ctx, generationPath, "application/json", body)
}

// fanOut posts the same request cfg.Count times. MAI endpoints return one image
// per request and reject n, so n > 1 becomes parallel requests; results keep
// request order and the first failure cancels the rest.
func (c *client) fanOut(ctx context.Context, path, contentType string, body []byte) ([][]byte, error) {
	if c.cfg.Count <= 1 {
		return c.post(ctx, path, contentType, body)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([][][]byte, c.cfg.Count)
	errs := make([]error, c.cfg.Count)
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				errs[i] = ctx.Err()
				return
			}
			defer func() { <-sem }()
			results[i], errs[i] = c.post(ctx, path, contentType, body)
			if errs[i] != nil {
				cancel()
			}
		}(i)
	}
	wg.Wait()

	if err := firstError(errs); err != nil {
		return nil, err
	}
	var images [][]byte
	for _, r := range results {
		images = append(images, r...)
	}
	return images, nil
}

// firstError prefers an API or transport error over the context cancellations
// it triggered in sibling requests.
func firstError(errs []error) error {
	var canceled error
	for _, err := range errs {
		switch {
		case err == nil:
		case errors.Is(err, context.Canceled):
			canceled = err
		default:
			return err
		}
	}
	return canceled
}

// edit posts 1-5 reference images plus a prompt to the MAI edits endpoint.
// Images are sent as repeated "image" fields in upload order, so the prompt can
// refer to them as "image 1", "image 2", and so on.
func (c *client) edit(ctx context.Context, prompt string, imagePaths []string) ([][]byte, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	fields := [][2]string{{"model", c.cfg.Model}, {"prompt", prompt}}
	if bg := c.background(); bg != "" {
		fields = append(fields, [2]string{"background", bg})
	}
	for _, f := range fields {
		if err := mw.WriteField(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	for _, p := range imagePaths {
		if err := addFilePart(mw, "image", p); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	return c.fanOut(ctx, editPath, mw.FormDataContentType(), body.Bytes())
}

// Retry policy for 429 responses. MAI deployments have low request-per-minute
// limits, so parallel or back-to-back runs routinely hit them.
const (
	maxRetries        = 3
	defaultRetryAfter = 10 * time.Second
	maxRetryAfter     = 60 * time.Second
)

// post sends body to path and decodes the image response, retrying rate-limited
// requests after the server's Retry-After delay while ctx allows.
func (c *client) post(ctx context.Context, path, contentType string, body []byte) ([][]byte, error) {
	url := strings.TrimRight(c.cfg.Endpoint, "/") + path
	for attempt := 0; ; attempt++ {
		images, retryIn, err := c.attempt(ctx, url, contentType, body)
		if retryIn < 0 || attempt == maxRetries {
			return images, err
		}
		timer := time.NewTimer(retryIn)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, err
		case <-timer.C:
		}
	}
}

// attempt performs one request bounded by cfg.Timeout. For a 429 response it
// returns the API error plus the delay before retrying; otherwise retryIn < 0.
func (c *client) attempt(ctx context.Context, url, contentType string, body []byte) (images [][]byte, retryIn time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(c.cfg.Timeout)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, -1, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, -1, err
	}
	defer resp.Body.Close()
	images, err = decodeImageResponse(resp)
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, retryAfter(resp.Header), err
	}
	return images, -1, err
}

// retryAfter reads retry-after-ms or Retry-After (seconds), capped and with a
// default when the server sends neither.
func retryAfter(h http.Header) time.Duration {
	d := defaultRetryAfter
	if ms, err := strconv.Atoi(h.Get("retry-after-ms")); err == nil && ms >= 0 {
		d = time.Duration(ms) * time.Millisecond
	} else if sec, err := strconv.Atoi(h.Get("Retry-After")); err == nil && sec >= 0 {
		d = time.Duration(sec) * time.Second
	}
	return min(d, maxRetryAfter)
}

// addFilePart streams a file into the multipart writer under the given field
// name, setting a content type inferred from the file extension.
func addFilePart(mw *multipart.Writer, field, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	defer f.Close()

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, field, filepath.Base(path)))
	h.Set("Content-Type", contentTypeFor(path))
	part, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	if _, err := io.Copy(part, f); err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	return nil
}

// contentTypeFor returns the MIME type for a supported image extension,
// defaulting to application/octet-stream for unknown extensions.
func contentTypeFor(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	default:
		return "application/octet-stream"
	}
}

// decodeImageResponse reads an image endpoint response, mapping non-2xx status
// to a structured apiErr and decoding each base64 image payload. Generations
// and edits return the same response shape.
func decodeImageResponse(resp *http.Response) ([][]byte, error) {
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, respBody)
	}

	var parsed generationResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}
	if len(parsed.Data) == 0 {
		return nil, &apiErr{status: resp.StatusCode, message: "response contained no image data", raw: string(respBody)}
	}

	images := make([][]byte, 0, len(parsed.Data))
	for i, d := range parsed.Data {
		if d.B64JSON == "" {
			return nil, &apiErr{status: resp.StatusCode, message: fmt.Sprintf("empty b64_json at index %d", i), raw: string(respBody)}
		}
		decoded, err := base64.StdEncoding.DecodeString(d.B64JSON)
		if err != nil {
			return nil, fmt.Errorf("decoding image %d: %w", i, err)
		}
		images = append(images, decoded)
	}
	return images, nil
}

// parseAPIError extracts a structured error from a non-2xx body.
func parseAPIError(status int, body []byte) error {
	e := &apiErr{status: status, raw: string(body)}
	var ae apiError
	if err := json.Unmarshal(body, &ae); err == nil {
		e.code = ae.Error.Code
		e.message = ae.Error.Message
	}
	return e
}

// outputNames derives output filenames from a stem. For a single image it
// returns the stem unchanged; for multiple it inserts a 1-based index before the
// extension (e.g. img.png -> img_1.png, img_2.png).
func outputNames(stem string, count int) []string {
	if count <= 1 {
		return []string{stem}
	}
	names := make([]string, count)
	for i := range names {
		names[i] = outputName(stem, count, i)
	}
	return names
}

func outputName(stem string, count, index int) string {
	if count <= 1 {
		return stem
	}
	ext := filepath.Ext(stem)
	return fmt.Sprintf("%s_%d%s", strings.TrimSuffix(stem, ext), index+1, ext)
}

func outputExistsError(name string) error {
	return fmt.Errorf("output %s already exists (use --force to overwrite)", name)
}

func checkOutputPaths(stem string, count int) error {
	for i := 0; i < count; i++ {
		name := outputName(stem, count, i)
		if _, err := os.Lstat(name); err == nil {
			return outputExistsError(name)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("checking output %s: %w", name, err)
		}
	}
	return nil
}

func writeImage(name string, image []byte, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE
	if force {
		flags |= os.O_TRUNC
	} else {
		flags |= os.O_EXCL
	}
	f, err := os.OpenFile(name, flags, 0o644)
	if err != nil {
		if !force && errors.Is(err, os.ErrExist) {
			return outputExistsError(name)
		}
		return fmt.Errorf("writing %s: %w", name, err)
	}
	_, writeErr := f.Write(image)
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("writing %s: %w", name, err)
	}
	return nil
}

// writeImages writes each image to a derived filename and returns the paths.
func writeImages(stem string, images [][]byte, force bool) ([]string, error) {
	names := outputNames(stem, len(images))
	if !force {
		if err := checkOutputPaths(stem, len(images)); err != nil {
			return nil, err
		}
	}
	for i, img := range images {
		if err := writeImage(names[i], img, force); err != nil {
			return nil, err
		}
	}
	return names, nil
}
