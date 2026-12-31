package qqbot

import (
	"fmt"
	"strings"

	"rsc.io/qr"
)

const qrQuietZone = 4

// GenerateQRSVG encodes text as a self-contained SVG QR code without external
// image or script dependencies.
func GenerateQRSVG(text string) ([]byte, error) {
	if text == "" {
		return nil, fmt.Errorf("QR text is required")
	}
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, fmt.Errorf("encode QR code: %w", err)
	}
	dimension := code.Size + 2*qrQuietZone
	var path strings.Builder
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if !code.Black(x, y) {
				continue
			}
			fmt.Fprintf(&path, "M%d %dh1v1h-1z", x+qrQuietZone, y+qrQuietZone)
		}
	}
	svg := fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges"><rect width="%d" height="%d" fill="#ffffff"/><path d="%s" fill="#000000"/></svg>`,
		dimension, dimension, dimension, dimension, path.String(),
	)
	return []byte(svg), nil
}
