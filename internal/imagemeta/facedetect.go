package imagemeta

import (
	"bytes"
	_ "embed"
	"image"

	pigo "github.com/esimov/pigo/core"
	"github.com/nfnt/resize"
	"github.com/pkg/errors"
)

// Face detection is provided by the Pigo library
// (github.com/esimov/pigo), a pure Go implementation of the
// Viola-Jones object detection framework. It needs no c bindings and
// no third party binaries, as requested in the issue. The cascade
// file below is the pre-trained face cascade shipped with Pigo (MIT),
// embedded into the binary so no file has to be deployed alongside it.
var (
	// faceCascadeFile is the pre-trained face cascade shipped with
	// Pigo (MIT), embedded into the binary so no file has to be
	// deployed alongside it.
	//
	//go:embed data/facefinder
	faceCascadeFile []byte
)

// Detection parameters, tuned against the sample set in testdata
// (real portraits/selfies at avatar sizes vs logos, solid colours,
// text and still-life images):
//
//   - minFaceSize keeps the scan useful on the small images avatars
//     are stored and rendered at (100-400px squares).
//   - faceScoreThreshold is deliberately kept moderate: the goal is
//     to keep spam (logos, random pictures) out without rejecting
//     legitimate profile photos. Clustered detections below this
//     score are treated as noise. Haar cascades can still produce an
//     occasional false positive on highly textured natural images;
//     the threshold errs on the side of not rejecting real users.
const (
	minFaceSize        = 20
	faceScoreThreshold = 5.0
	// maxDetectionDimension caps the size of the image the cascade
	// runs on; larger images are downscaled first, which keeps the
	// scan fast and the parameters above meaningful.
	maxDetectionDimension = 800
)

// loadFaceClassifier unpacks the embedded cascade. Unpacking takes
// a few milliseconds and face detection only runs on the low
// frequency signup / profile update paths, so the classifier is
// deliberately not kept in a global variable.
func loadFaceClassifier() (*pigo.Pigo, error) {
	return pigo.NewPigo().Unpack(faceCascadeFile)
}

// ContainsFace reports whether at least one face is detected in img.
func ContainsFace(img image.Image) (bool, error) {
	classifier, err := loadFaceClassifier()
	if err != nil {
		return false, errors.Wrap(err, "load face cascade classifier")
	}

	bounds := img.Bounds()
	cols, rows := bounds.Dx(), bounds.Dy()
	if cols == 0 || rows == 0 {
		return false, nil
	}
	if cols > maxDetectionDimension || rows > maxDetectionDimension {
		img = resize.Thumbnail(maxDetectionDimension, maxDetectionDimension, img, resize.Lanczos3)
		bounds = img.Bounds()
		cols, rows = bounds.Dx(), bounds.Dy()
	}

	maxFaceSize := cols
	if rows > maxFaceSize {
		maxFaceSize = rows
	}

	params := pigo.CascadeParams{
		MinSize:     minFaceSize,
		MaxSize:     maxFaceSize,
		ShiftFactor: 0.1,
		ScaleFactor: 1.1,
		ImageParams: pigo.ImageParams{
			Pixels: pigo.RgbToGrayscale(img),
			Rows:   rows,
			Cols:   cols,
			Dim:    cols,
		},
	}

	detections := classifier.RunCascade(params, 0.0)
	detections = classifier.ClusterDetections(detections, 0.2)
	for _, det := range detections {
		if float64(det.Q) >= faceScoreThreshold {
			return true, nil
		}
	}
	return false, nil
}

// ContainsFaceInBytes decodes image bytes (jpeg/png) and reports
// whether a face is detected in them.
func ContainsFaceInBytes(imageBytes []byte) (bool, error) {
	img, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		return false, errors.Wrap(err, "decode image for face detection")
	}
	return ContainsFace(img)
}
