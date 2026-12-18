package sticker

import (
	"bytes"
	"errors"
	"golang.org/x/image/webp"
	"image"
)

// Check the header before allocating the decoded image. Leave unsupported
// stickers in their original format, as for any other decoding error.
func Decode(b []byte) (image.Image, error) {
	if len(b) > 8<<20 {
		return nil, errors.New("sticker exceeds byte limit")
	}
	cfg, err := webp.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, errors.New("sticker exceeds dimension limit")
	}
	return webp.Decode(bytes.NewReader(b))
}
