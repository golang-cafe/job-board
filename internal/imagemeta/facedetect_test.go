package imagemeta

import (
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"testing"
)

func loadTestImage(t *testing.T, name string) image.Image {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("open test image %s: %v", name, err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("decode test image %s: %v", name, err)
	}
	return img
}

// TestContainsFace runs the detector against real photographs and
// typical spam uploads. The face set uses avatar-like compositions
// (a centred square crop, the way the profile image cropper stores
// them) at the sizes avatars are stored and rendered at.
func TestContainsFace(t *testing.T) {
	cases := []struct {
		file string
		want bool
	}{
		// real faces
		{file: "face-portrait.jpg", want: true},
		{file: "face-selfie.jpg", want: true},
		{file: "face-two-people.jpg", want: true},
		{file: "face-pair.jpg", want: true},
		{file: "face-small.jpg", want: true},
		// no faces: the spam this feature exists to keep out
		{file: "noface-logo.png", want: false},
		{file: "noface-solid.png", want: false},
		{file: "noface-checker.png", want: false},
		{file: "noface-still-life.jpg", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			got, err := ContainsFace(loadTestImage(t, tc.file))
			if err != nil {
				t.Fatalf("ContainsFace(%s): %v", tc.file, err)
			}
			if got != tc.want {
				t.Errorf("ContainsFace(%s) = %v, want %v", tc.file, got, tc.want)
			}
		})
	}
}

func TestContainsFaceInBytes(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "face-portrait.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := ContainsFaceInBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !got {
		t.Error("expected face to be detected in portrait bytes")
	}

	if _, err := ContainsFaceInBytes([]byte("this is not an image")); err == nil {
		t.Error("expected error for undecodable bytes")
	}
}
