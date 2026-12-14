package editorial

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/gen2brain/webp"
)

// Transparent artwork must stay transparent in WebP, at the requested width.
func TestWebPRenditionKeepsTransparencyAndWidth(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 1000, 500))
	for y := 0; y < 500; y++ {
		for x := 0; x < 1000; x++ {
			alpha := uint8(255)
			if x < 500 {
				alpha = 0
			}
			source.SetNRGBA(x, y, color.NRGBA{uint8(x / 4), uint8(y / 2), 90, alpha})
		}
	}
	var original bytes.Buffer
	if err := png.Encode(&original, source); err != nil {
		t.Fatal(err)
	}
	rendition, err := PrepareWebPRendition(original.Bytes(), 640)
	if err != nil || rendition.MIME != "image/webp" {
		t.Fatalf("rendition %q, %v", rendition.MIME, err)
	}
	decoded, err := webp.Decode(bytes.NewReader(rendition.Content))
	if err != nil || decoded.Bounds().Dx() != 640 || decoded.Bounds().Dy() != 320 {
		t.Fatalf("decoded %v, %v", decoded.Bounds(), err)
	}
	if _, _, _, a := decoded.At(10, 10).RGBA(); a != 0 {
		t.Fatalf("transparent pixel alpha = %d", a)
	}
	if _, _, _, a := decoded.At(630, 10).RGBA(); a != 0xffff {
		t.Fatalf("opaque pixel alpha = %d", a)
	}
	if _, err := PrepareWebPRendition(original.Bytes(), 5000); err == nil {
		t.Fatal("unbounded width accepted")
	}
}
