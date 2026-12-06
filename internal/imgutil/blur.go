// Package imgutil holds small image manipulation helpers built only
// on the standard library.
package imgutil

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
)

// BoxBlur returns a copy of src blurred with a separable box blur of
// the given radius (in pixels): one horizontal pass followed by one
// vertical pass, which is equivalent to a full 2D box blur but linear
// in the radius. A radius below 1 returns an unmodified copy.
//
// It is used to blur developer profile images on the backend before
// they are served to visitors who are not logged in (issue #108: the
// old CSS-only blur could be bypassed by opening the image URL
// directly).
func BoxBlur(src image.Image, radius int) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	// Work on a plain RGBA copy first.
	flat := make([]color.RGBA64, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, b, a := src.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			flat[y*w+x] = color.RGBA64{R: uint16(r), G: uint16(g), B: uint16(b), A: uint16(a)}
		}
	}
	if radius < 1 {
		return toRGBA(flat, w, h)
	}
	blurPass := func(in []color.RGBA64, horizontal bool) []color.RGBA64 {
		out := make([]color.RGBA64, w*h)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				var rSum, gSum, bSum, aSum, count uint32
				for d := -radius; d <= radius; d++ {
					xx, yy := x, y
					if horizontal {
						xx = x + d
					} else {
						yy = y + d
					}
					if xx < 0 || xx >= w || yy < 0 || yy >= h {
						continue
					}
					c := in[yy*w+xx]
					rSum += uint32(c.R)
					gSum += uint32(c.G)
					bSum += uint32(c.B)
					aSum += uint32(c.A)
					count++
				}
				out[y*w+x] = color.RGBA64{
					R: uint16(rSum / count),
					G: uint16(gSum / count),
					B: uint16(bSum / count),
					A: uint16(aSum / count),
				}
			}
		}
		return out
	}
	return toRGBA(blurPass(blurPass(flat, true), false), w, h)
}

func toRGBA(flat []color.RGBA64, w, h int) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(x, y, flat[y*w+x])
		}
	}
	return dst
}

// BlurBytes decodes imageBytes (JPEG or PNG), box-blurs it and
// re-encodes it in the same format. mediaType must be "image/jpeg",
// "image/jpg" or "image/png"; anything else is returned unchanged.
func BlurBytes(imageBytes []byte, mediaType string, radius int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		return nil, err
	}
	blurred := BoxBlur(img, radius)
	buf := new(bytes.Buffer)
	switch mediaType {
	case "image/jpg", "image/jpeg":
		if err := jpeg.Encode(buf, blurred, nil); err != nil {
			return nil, err
		}
	case "image/png":
		if err := png.Encode(buf, blurred); err != nil {
			return nil, err
		}
	default:
		return imageBytes, nil
	}
	return buf.Bytes(), nil
}
