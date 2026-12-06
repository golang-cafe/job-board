// Package facedetect provides pure-Go face detection for uploaded
// developer profile images. It wraps the Pigo face detector
// (github.com/esimov/pigo) with its cascade file embedded, so it needs
// no cgo, no external binaries and no network access at runtime —
// exactly what issue #108 asks for.
package facedetect

import (
	_ "embed"
	"image"
	"sync"

	pigo "github.com/esimov/pigo/core"
)

//go:embed facefinder
var cascadeFile []byte

var (
	detectorOnce sync.Once
	detector     *pigo.Pigo
	detectorErr  error
)

func loadDetector() (*pigo.Pigo, error) {
	detectorOnce.Do(func() {
		detector, detectorErr = pigo.NewPigo().Unpack(cascadeFile)
	})
	return detector, detectorErr
}

// ContainsFace reports whether at least one face is detected in img.
// A detection only counts when its quality score clears the same
// threshold the upstream pigo examples use (Q > 5.0), which keeps
// false positives on logos and abstract images from passing as faces.
func ContainsFace(img image.Image) (bool, error) {
	p, err := loadDetector()
	if err != nil {
		return false, err
	}
	bounds := img.Bounds()
	cols, rows := bounds.Dx(), bounds.Dy()
	if cols == 0 || rows == 0 {
		return false, nil
	}
	minSize := 20
	if rows < minSize || cols < minSize {
		return false, nil
	}
	maxSize := rows
	if cols > maxSize {
		maxSize = cols
	}
	params := pigo.CascadeParams{
		MinSize:     minSize,
		MaxSize:     maxSize,
		ShiftFactor: 0.1,
		ScaleFactor: 1.1,
		ImageParams: pigo.ImageParams{
			Pixels: pigo.RgbToGrayscale(img),
			Rows:   rows,
			Cols:   cols,
			Dim:    cols,
		},
	}
	detections := p.RunCascade(params, 0.0)
	detections = p.ClusterDetections(detections, 0.2)
	for _, det := range detections {
		if det.Q > 5.0 {
			return true, nil
		}
	}
	return false, nil
}
