package preprocess

import (
	"image"
	"image/color"
	"image/draw"
)

// PadNeutral returns a copy of img surrounded by a thin neutral border whose colour is the
// average of the image's outer edge. This prevents a tightly cropped card (corners flush with
// the image border) from being reported as "thiếu góc" by the vision model, without changing
// the card content itself.
//
// ratio is the border width relative to the longest edge (0.035 = 3.5%).
func PadNeutral(img image.Image, ratio float64) image.Image {
	if img == nil {
		return nil
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w < 2 || h < 2 {
		return img
	}

	longest := w
	if h > longest {
		longest = h
	}
	pad := int(float64(longest)*ratio + 0.5)
	if pad < 8 {
		pad = 8
	}
	if pad > 48 {
		pad = 48
	}

	// Average of the outermost pixels keeps the border visually continuous with the photo.
	var sr, sg, sb, n uint64
	add := func(x, y int) {
		r, g, b, _ := img.At(x, y).RGBA()
		sr += uint64(r >> 8)
		sg += uint64(g >> 8)
		sb += uint64(b >> 8)
		n++
	}
	for x := 0; x < w; x++ {
		add(x, bounds.Min.Y)
		add(x, bounds.Max.Y-1)
	}
	for y := 0; y < h; y++ {
		add(bounds.Min.X, y)
		add(bounds.Max.X-1, y)
	}
	bg := color.RGBA{R: uint8(sr / n), G: uint8(sg / n), B: uint8(sb / n), A: 255}

	dst := image.NewRGBA(image.Rect(0, 0, w+2*pad, h+2*pad))
	draw.Draw(dst, dst.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	draw.Draw(dst, image.Rect(pad, pad, pad+w, pad+h), img, bounds.Min, draw.Src)
	return dst
}
