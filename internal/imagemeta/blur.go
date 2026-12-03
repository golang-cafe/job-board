package imagemeta

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"

	"github.com/pkg/errors"
)

// The functions in this file blur images on the backend, in pure Go
// with the standard library only. Developer profile pictures used to
// be blurred with a CSS filter while the original file stayed
// publicly downloadable by anyone; serving a blurred variant from
// the server closes that hole.

// blurRadiusFor returns the box blur radius to use for an image of
// the given width: roughly 2% of the width, so the result is blurred
// by the same visual amount at any rendered size.
func blurRadiusFor(width int) int {
	radius := width / 50
	if radius < 2 {
		radius = 2
	}
	if radius > 30 {
		radius = 30
	}
	return radius
}

// BlurImage returns a blurred copy of src. Three passes of a
// separable box blur approximate a Gaussian blur. The source image
// is not modified.
func BlurImage(src image.Image) image.Image {
	bounds := src.Bounds()
	radius := blurRadiusFor(bounds.Dx())

	dst := image.NewNRGBA(bounds)
	draw.Draw(dst, bounds, src, bounds.Min, draw.Src)

	for i := 0; i < 3; i++ {
		dst = boxBlurVertical(boxBlurHorizontal(dst, radius), radius)
	}
	return dst
}

// EncodeImage encodes img in the format named by mediaType
// ("image/png" produces png, anything else jpeg), matching how media
// is encoded elsewhere on the site.
func EncodeImage(img image.Image, mediaType string) ([]byte, error) {
	buf := new(bytes.Buffer)
	if mediaType == "image/png" {
		if err := png.Encode(buf, img); err != nil {
			return nil, errors.Wrap(err, "encode png image")
		}
		return buf.Bytes(), nil
	}
	if err := jpeg.Encode(buf, img, nil); err != nil {
		return nil, errors.Wrap(err, "encode jpeg image")
	}
	return buf.Bytes(), nil
}

// BlurImageBytes decodes image bytes, blurs the image and re-encodes
// it in its original format (jpeg or png), returning the new bytes.
func BlurImageBytes(imageBytes []byte, mediaType string) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		return nil, errors.Wrap(err, "decode image for blurring")
	}
	return EncodeImage(BlurImage(img), mediaType)
}

// boxBlurHorizontal returns a copy of src blurred along the x axis
// only, using a sliding window sum.
func boxBlurHorizontal(src *image.NRGBA, radius int) *image.NRGBA {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dst := image.NewNRGBA(bounds)
	window := 2*radius + 1

	for y := 0; y < h; y++ {
		var rSum, gSum, bSum, aSum uint32
		for x := -radius; x <= radius; x++ {
			c := src.NRGBAAt(bounds.Min.X+clampIndex(x, w-1), bounds.Min.Y+y)
			rSum += uint32(c.R)
			gSum += uint32(c.G)
			bSum += uint32(c.B)
			aSum += uint32(c.A)
		}
		for x := 0; x < w; x++ {
			dst.SetNRGBA(bounds.Min.X+x, bounds.Min.Y+y, nrgbaAvg(rSum, gSum, bSum, aSum, window))
			cOut := src.NRGBAAt(bounds.Min.X+clampIndex(x-radius, w-1), bounds.Min.Y+y)
			cIn := src.NRGBAAt(bounds.Min.X+clampIndex(x+radius+1, w-1), bounds.Min.Y+y)
			rSum += uint32(cIn.R) - uint32(cOut.R)
			gSum += uint32(cIn.G) - uint32(cOut.G)
			bSum += uint32(cIn.B) - uint32(cOut.B)
			aSum += uint32(cIn.A) - uint32(cOut.A)
		}
	}
	return dst
}

// boxBlurVertical returns a copy of src blurred along the y axis
// only, using a sliding window sum.
func boxBlurVertical(src *image.NRGBA, radius int) *image.NRGBA {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	dst := image.NewNRGBA(bounds)
	window := 2*radius + 1

	for x := 0; x < w; x++ {
		var rSum, gSum, bSum, aSum uint32
		for y := -radius; y <= radius; y++ {
			c := src.NRGBAAt(bounds.Min.X+x, bounds.Min.Y+clampIndex(y, h-1))
			rSum += uint32(c.R)
			gSum += uint32(c.G)
			bSum += uint32(c.B)
			aSum += uint32(c.A)
		}
		for y := 0; y < h; y++ {
			dst.SetNRGBA(bounds.Min.X+x, bounds.Min.Y+y, nrgbaAvg(rSum, gSum, bSum, aSum, window))
			cOut := src.NRGBAAt(bounds.Min.X+x, bounds.Min.Y+clampIndex(y-radius, h-1))
			cIn := src.NRGBAAt(bounds.Min.X+x, bounds.Min.Y+clampIndex(y+radius+1, h-1))
			rSum += uint32(cIn.R) - uint32(cOut.R)
			gSum += uint32(cIn.G) - uint32(cOut.G)
			bSum += uint32(cIn.B) - uint32(cOut.B)
			aSum += uint32(cIn.A) - uint32(cOut.A)
		}
	}
	return dst
}

func nrgbaAvg(rSum, gSum, bSum, aSum uint32, window int) color.NRGBA {
	w := uint32(window)
	return color.NRGBA{R: uint8(rSum / w), G: uint8(gSum / w), B: uint8(bSum / w), A: uint8(aSum / w)}
}

// clampIndex clamps v to the valid index range [0, max].
func clampIndex(v, max int) int {
	if v < 0 {
		return 0
	}
	if v > max {
		return max
	}
	return v
}
