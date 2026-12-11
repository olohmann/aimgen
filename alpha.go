package main

import (
	"bytes"
	"image/png"
)

// hasTransparency reports whether a PNG contains at least one non-opaque pixel.
// It decodes the image instead of reading the color type, because a model can
// return an RGBA PNG whose alpha is fully opaque.
func hasTransparency(data []byte) (bool, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	// Every image type produced by image/png implements Opaque.
	o, ok := img.(interface{ Opaque() bool })
	return ok && !o.Opaque(), nil
}
