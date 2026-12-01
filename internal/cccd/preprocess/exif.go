package preprocess

import (
	"encoding/binary"
	"image"
	"image/color"
)

// ParseJPEGExifOrientation extracts the EXIF Orientation tag (0x0112) from raw JPEG bytes.
// Returns 1 (normal) if the image is not JPEG or has no valid EXIF orientation tag.
func ParseJPEGExifOrientation(raw []byte) int {
	if len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xD8 {
		return 1
	}

	pos := 2
	for pos+4 <= len(raw) {
		if raw[pos] != 0xFF {
			break
		}
		// Skip fill bytes 0xFF
		for pos < len(raw) && raw[pos] == 0xFF {
			pos++
		}
		if pos >= len(raw) {
			break
		}
		marker := raw[pos]
		pos++

		// EOI (0xD9) or SOS (0xDA) ends metadata segments
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		// Standalone markers (RST0-RST7, TEM) have no length field
		if (marker >= 0xD0 && marker <= 0xD7) || marker == 0x01 {
			continue
		}
		if pos+2 > len(raw) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(raw[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(raw) {
			break
		}

		// APP1 (0xE1) with "Exif\x00\x00" header
		if marker == 0xE1 && segLen >= 8 {
			payload := raw[pos+2 : pos+segLen]
			if len(payload) >= 14 && string(payload[:6]) == "Exif\x00\x00" {
				if orient := parseTIFFOrientation(payload[6:]); orient >= 1 && orient <= 8 {
					return orient
				}
			}
		}

		pos += segLen
	}

	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}

	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}

	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}

	ifdOffset := int(bo.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 1
	}

	numEntries := int(bo.Uint16(tiff[ifdOffset : ifdOffset+2]))
	entryStart := ifdOffset + 2
	for i := 0; i < numEntries; i++ {
		off := entryStart + i*12
		if off+12 > len(tiff) {
			break
		}
		tag := bo.Uint16(tiff[off : off+2])
		if tag == 0x0112 {
			fieldType := bo.Uint16(tiff[off+2 : off+4])
			count := bo.Uint32(tiff[off+4 : off+8])
			if fieldType == 3 && count >= 1 {
				val := int(bo.Uint16(tiff[off+8 : off+10]))
				if val >= 1 && val <= 8 {
					return val
				}
			}
			return 1
		}
	}

	return 1
}

// AutoOrient reads the EXIF Orientation tag from raw bytes and applies the corresponding
// lossless orthogonal rotation/flip to img in memory.
func AutoOrient(img image.Image, raw []byte) image.Image {
	if img == nil {
		return nil
	}
	orient := ParseJPEGExifOrientation(raw)
	return ApplyOrientation(img, orient)
}

// ApplyOrientation transforms img according to an EXIF Orientation value (1..8).
func ApplyOrientation(img image.Image, orientation int) image.Image {
	if img == nil || orientation <= 1 || orientation > 8 {
		return img
	}

	bounds := img.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return img
	}

	dstW, dstH := srcW, srcH
	if orientation >= 5 && orientation <= 8 {
		dstW, dstH = srcH, srcW
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for dy := 0; dy < dstH; dy++ {
		for dx := 0; dx < dstW; dx++ {
			var sx, sy int
			switch orientation {
			case 2: // Flip Horizontal
				sx, sy = srcW-1-dx, dy
			case 3: // Rotate 180
				sx, sy = srcW-1-dx, srcH-1-dy
			case 4: // Flip Vertical
				sx, sy = dx, srcH-1-dy
			case 5: // Transpose
				sx, sy = dy, dx
			case 6: // Rotate 90 CW
				sx, sy = dy, srcH-1-dx
			case 7: // Transverse
				sx, sy = srcW-1-dy, srcH-1-dx
			case 8: // Rotate 270 CW (90 CCW)
				sx, sy = srcW-1-dy, dx
			}
			r, g, b, a := img.At(bounds.Min.X+sx, bounds.Min.Y+sy).RGBA()
			dst.SetRGBA(dx, dy, color.RGBA{
				R: uint8(r >> 8),
				G: uint8(g >> 8),
				B: uint8(b >> 8),
				A: uint8(a >> 8),
			})
		}
	}

	return dst
}
