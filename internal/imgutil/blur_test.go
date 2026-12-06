package imgutil

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestBoxBlurSoftensEdges(t *testing.T) {
	// Left half black, right half white: a hard edge.
	img := image.NewRGBA(image.Rect(0, 0, 20, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 20; x++ {
			if x < 10 {
				img.Set(x, y, color.RGBA{0, 0, 0, 255})
			} else {
				img.Set(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	blurred := BoxBlur(img, 3)
	r, _, _, _ := blurred.At(9, 2).RGBA()
	if r == 0 || r == 65535 {
		t.Fatalf("expected the edge pixel to be blended, got r=%d", r)
	}
	// Far from the edge the image stays (near) solid.
	r0, _, _, _ := blurred.At(0, 2).RGBA()
	if r0 > 2000 {
		t.Fatalf("expected far-left pixel to stay black, got r=%d", r0)
	}
}

func TestBlurBytesRoundTrip(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 20), uint8(y * 20), 128, 255})
		}
	}
	buf := new(bytes.Buffer)
	if err := png.Encode(buf, img); err != nil {
		t.Fatal(err)
	}
	out, err := BlurBytes(buf.Bytes(), "image/png", 2)
	if err != nil {
		t.Fatalf("BlurBytes: %v", err)
	}
	if len(out) == 0 {
		t.Fatal("expected non-empty blurred output")
	}
	if _, _, err := image.Decode(bytes.NewReader(out)); err != nil {
		t.Fatalf("blurred output does not decode: %v", err)
	}
}
