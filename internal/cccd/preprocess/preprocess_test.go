package preprocess

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"
)

func injectJPEGExifOrientation(t *testing.T, jpegBytes []byte, orientation uint16, littleEndian bool) []byte {
	t.Helper()
	if len(jpegBytes) < 2 || jpegBytes[0] != 0xFF || jpegBytes[1] != 0xD8 {
		t.Fatalf("invalid JPEG bytes")
	}

	var bo binary.ByteOrder = binary.BigEndian
	endianTag := []byte("MM")
	if littleEndian {
		bo = binary.LittleEndian
		endianTag = []byte("II")
	}

	// Build minimal TIFF payload: 8-byte header + 2-byte count + 12-byte IFD0 entry + 4-byte next IFD offset
	tiff := make([]byte, 26)
	copy(tiff[0:2], endianTag)
	bo.PutUint16(tiff[2:4], 0x002A)
	bo.PutUint32(tiff[4:8], 8) // IFD0 offset
	bo.PutUint16(tiff[8:10], 1)
	bo.PutUint16(tiff[10:12], 0x0112) // Tag: Orientation
	bo.PutUint16(tiff[12:14], 3)      // Type: SHORT
	bo.PutUint32(tiff[14:18], 1)      // Count: 1
	bo.PutUint16(tiff[18:20], orientation)
	bo.PutUint32(tiff[22:26], 0)

	app1Payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := uint16(len(app1Payload) + 2)

	var out bytes.Buffer
	out.Write(jpegBytes[:2]) // SOI
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(app1Payload)
	out.Write(jpegBytes[2:])
	return out.Bytes()
}

func TestParseJPEGExifOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 20, 10))
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	baseJPEG := buf.Bytes()

	if got := ParseJPEGExifOrientation(baseJPEG); got != 1 {
		t.Fatalf("expected orientation 1 when no EXIF, got %d", got)
	}
	if got := ParseJPEGExifOrientation([]byte("not-jpeg")); got != 1 {
		t.Fatalf("expected orientation 1 for non-JPEG, got %d", got)
	}

	le6 := injectJPEGExifOrientation(t, baseJPEG, 6, true)
	if got := ParseJPEGExifOrientation(le6); got != 6 {
		t.Fatalf("expected LE orientation 6, got %d", got)
	}

	be8 := injectJPEGExifOrientation(t, baseJPEG, 8, false)
	if got := ParseJPEGExifOrientation(be8); got != 8 {
		t.Fatalf("expected BE orientation 8, got %d", got)
	}
}

func TestAutoOrient_Rotations(t *testing.T) {
	// 40x20 image with a distinct red marker at top-left (0..4, 0..4)
	src := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 40; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	for y := 0; y < 5; y++ {
		for x := 0; x < 5; x++ {
			src.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 0, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}

	// Orientation 6 (Rotate 90 CW): 40x20 -> 20x40; top-left marker moves to top-right (x >= 15, y < 5)
	raw6 := injectJPEGExifOrientation(t, buf.Bytes(), 6, true)
	oriented6 := AutoOrient(src, raw6)
	b6 := oriented6.Bounds()
	if b6.Dx() != 20 || b6.Dy() != 40 {
		t.Fatalf("orientation 6: expected 20x40, got %dx%d", b6.Dx(), b6.Dy())
	}
	r, g, _, _ := oriented6.At(b6.Min.X+18, b6.Min.Y+1).RGBA()
	if (r>>8) < 200 || (g>>8) > 50 {
		t.Fatalf("orientation 6: expected red marker at top-right, got R=%d G=%d", r>>8, g>>8)
	}

	// Orientation 8 (Rotate 270 CW): 40x20 -> 20x40; top-left marker moves to bottom-left (x < 5, y >= 35)
	raw8 := injectJPEGExifOrientation(t, buf.Bytes(), 8, false)
	oriented8 := AutoOrient(src, raw8)
	b8 := oriented8.Bounds()
	if b8.Dx() != 20 || b8.Dy() != 40 {
		t.Fatalf("orientation 8: expected 20x40, got %dx%d", b8.Dx(), b8.Dy())
	}
	r, g, _, _ = oriented8.At(b8.Min.X+1, b8.Min.Y+38).RGBA()
	if (r>>8) < 200 || (g>>8) > 50 {
		t.Fatalf("orientation 8: expected red marker at bottom-left, got R=%d G=%d", r>>8, g>>8)
	}
}

func TestCropAndDeskew_DetectsCardAndFailsSafe(t *testing.T) {
	// 1. Dark background (600x450) with a bright rectangular ID card (~320x200, ratio ~1.6)
	img := image.NewRGBA(image.Rect(0, 0, 600, 450))
	for y := 0; y < 450; y++ {
		for x := 0; x < 600; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 25, G: 25, B: 25, A: 255})
		}
	}
	for y := 120; y < 320; y++ {
		for x := 140; x < 460; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 235, G: 235, B: 235, A: 255})
		}
	}

	cropped := CropAndDeskew(img)
	cb := cropped.Bounds()
	if cb.Dx() >= 580 || cb.Dy() >= 430 {
		t.Fatalf("expected card to be cropped from 600x450, got %dx%d", cb.Dx(), cb.Dy())
	}
	ratio := float64(cb.Dx()) / float64(cb.Dy())
	if ratio < 1.35 || ratio > 1.85 {
		t.Fatalf("expected cropped card aspect ratio near 1.6, got %.2f (%dx%d)", ratio, cb.Dx(), cb.Dy())
	}

	// 2. Uniform image (no card edges): must fail-safe without panic or destructive crop
	uniform := image.NewRGBA(image.Rect(0, 0, 300, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 300; x++ {
			uniform.SetRGBA(x, y, color.RGBA{R: 120, G: 120, B: 120, A: 255})
		}
	}
	resUniform := CropAndDeskew(uniform)
	if resUniform.Bounds().Dx() != 300 || resUniform.Bounds().Dy() != 200 {
		t.Fatalf("expected uniform image to remain 300x200, got %dx%d", resUniform.Bounds().Dx(), resUniform.Bounds().Dy())
	}
}

func TestCropAndDeskew_FallbackDeskew(t *testing.T) {
	// Create a 400x300 white image with horizontal text-like bars tilted by +5 degrees
	img := image.NewRGBA(image.Rect(0, 0, 400, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
		}
	}
	rad := 5.0 * math.Pi / 180.0
	slope := math.Tan(rad)
	for _, baseY := range []int{80, 120, 160, 200} {
		for x := 60; x < 340; x++ {
			yc := baseY + int(math.Round(float64(x-200)*slope))
			for dy := -2; dy <= 2; dy++ {
				if yc+dy >= 0 && yc+dy < 300 {
					img.SetRGBA(x, yc+dy, color.RGBA{R: 20, G: 20, B: 20, A: 255})
				}
			}
		}
	}

	out := CropAndDeskew(img)
	if out == nil || out.Bounds().Dx() < 350 || out.Bounds().Dy() < 250 {
		t.Fatalf("unexpected deskew output bounds: %+v", out.Bounds())
	}
}

func TestEnhance_BrightensDarkImageAndPreservesBounds(t *testing.T) {
	// Dark low-contrast image (meanY ~ 45)
	dark := image.NewRGBA(image.Rect(0, 0, 200, 150))
	for y := 0; y < 150; y++ {
		for x := 0; x < 200; x++ {
			v := uint8(35)
			if (x/20+y/20)%2 == 0 {
				v = 55
			}
			dark.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}

	out := Enhance(dark, DefaultEnhanceOptions())
	if out.Bounds().Dx() != 200 || out.Bounds().Dy() != 150 {
		t.Fatalf("expected 200x150 output, got %dx%d", out.Bounds().Dx(), out.Bounds().Dy())
	}

	var sumLuma float64
	for y := 0; y < 150; y++ {
		for x := 0; x < 200; x++ {
			r, g, b, _ := out.At(x, y).RGBA()
			sumLuma += 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(b>>8)
		}
	}
	meanLuma := sumLuma / float64(200*150)
	if meanLuma <= 70.0 {
		t.Fatalf("expected Enhance to brighten dark image above 70 luma, got %.2f", meanLuma)
	}

	// Tiny image edge case should not panic
	tiny := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if resTiny := Enhance(tiny, DefaultEnhanceOptions()); resTiny.Bounds().Dx() != 8 {
		t.Fatalf("expected tiny image unchanged")
	}
}
