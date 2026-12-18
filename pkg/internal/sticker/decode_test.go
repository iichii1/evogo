package sticker

import (
	"bytes"
	native "github.com/chai2010/webp"
	"image"
	"testing"
)

func TestDecodeBudget(t *testing.T) {
	for _, n := range []int{16, 4097} {
		var b bytes.Buffer
		if err := native.Encode(&b, image.NewNRGBA(image.Rect(0, 0, n, 1)), &native.Options{Lossless: true}); err != nil {
			t.Fatal(err)
		}
		img, err := Decode(b.Bytes())
		if n == 16 && (err != nil || img.Bounds().Dx() != n) {
			t.Fatal("valid sticker failed")
		}
		if n > 4096 && err == nil {
			t.Fatal("oversized sticker accepted")
		}
	}
	for _, data := range [][]byte{nil, []byte("RIFF"), make([]byte, 8<<20+1)} {
		if _, err := Decode(data); err == nil {
			t.Error("invalid sticker accepted")
		}
	}
}
