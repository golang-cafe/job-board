package imagemeta

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"os"
	"path/filepath"
	"testing"
)

// pixelDiffers compares images at 8-bit channel precision, which is
// what the stored jpeg/png media carries.
func pixelDiffers(a, b image.Image) bool {
	bounds := a.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			if ar>>8 != br>>8 || ag>>8 != bg>>8 || ab>>8 != bb>>8 {
				return true
			}
		}
	}
	return false
}

func TestBlurImageSoftensCheckerboard(t *testing.T) {
	// a 2-colour checkerboard: after blurring, pixels near the
	// centre must be pulled towards the average of both colours
	src := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			if (x/10+y/10)%2 == 0 {
				src.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
			}
		}
	}

	out := BlurImage(src)
	if out.Bounds() != src.Bounds() {
		t.Fatalf("bounds changed: got %v want %v", out.Bounds(), src.Bounds())
	}
	if !pixelDiffers(src, out) {
		t.Error("expected blurred image to differ from the source")
	}
	r, g, b, _ := out.At(50, 50).RGBA()
	for name, v := range map[string]uint32{"r": r, "g": g, "b": b} {
		if v < 80<<8 || v > 175<<8 {
			t.Errorf("expected centre pixel %s channel pulled towards mid grey, got %d", name, v>>8)
		}
	}
}

func TestBlurImageDoesNotModifySource(t *testing.T) {
	src := loadTestImage(t, "face-portrait.jpg")
	before := image.NewNRGBA(src.Bounds())
	draw.Draw(before, src.Bounds(), src, src.Bounds().Min, draw.Src)
	_ = BlurImage(src)
	if pixelDiffers(before, src) {
		t.Error("BlurImage modified its source image")
	}
}

func TestBlurImageBytesRoundTrip(t *testing.T) {
	orig, err := os.ReadFile(filepath.Join("testdata", "face-portrait.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	blurred, err := BlurImageBytes(orig, "image/jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(orig, blurred) {
		t.Error("expected blurred bytes to differ from the original bytes")
	}
	origImg, _, err := image.Decode(bytes.NewReader(orig))
	if err != nil {
		t.Fatal(err)
	}
	blurredImg, _, err := image.Decode(bytes.NewReader(blurred))
	if err != nil {
		t.Fatal(err)
	}
	if blurredImg.Bounds() != origImg.Bounds() {
		t.Errorf("bounds changed: got %v want %v", blurredImg.Bounds(), origImg.Bounds())
	}
	if !pixelDiffers(origImg, blurredImg) {
		t.Error("expected pixel-level difference between original and blurred image")
	}
}
