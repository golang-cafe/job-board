package facedetect

import (
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
)

func TestContainsFaceDetectsFace(t *testing.T) {
	f, err := os.Open("testdata/face.jpg")
	if err != nil {
		t.Fatalf("open testdata: %v", err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("decode testdata: %v", err)
	}
	found, err := ContainsFace(img)
	if err != nil {
		t.Fatalf("ContainsFace: %v", err)
	}
	if !found {
		t.Fatal("expected a face to be detected in testdata/face.jpg")
	}
}

func TestContainsFaceRejectsNonFace(t *testing.T) {
	// A flat geometric pattern (vertical stripes) contains no face.
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for x := 0; x < 200; x++ {
		c := color.RGBA{255, 255, 255, 255}
		if (x/20)%2 == 0 {
			c = color.RGBA{0, 0, 0, 255}
		}
		for y := 0; y < 200; y++ {
			img.Set(x, y, c)
		}
	}
	found, err := ContainsFace(img)
	if err != nil {
		t.Fatalf("ContainsFace: %v", err)
	}
	if found {
		t.Fatal("expected no face in a striped pattern image")
	}
}
