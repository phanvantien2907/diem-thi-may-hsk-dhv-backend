package preprocess

import (
	"image"
	"image/color"
	"math"
)

// EnhanceOptions configures luma-channel image enhancement for ID card OCR readability.
type EnhanceOptions struct {
	EnableDenoise bool
	EnableGamma   bool
	EnableCLAHE   bool
	CLAHETiles    int
	CLAHEClip     float64
	SharpenAmount float64
}

// DefaultEnhanceOptions returns balanced defaults for CCCD text legibility without distorting colors.
func DefaultEnhanceOptions() EnhanceOptions {
	return EnhanceOptions{
		EnableDenoise: true,
		EnableGamma:   true,
		EnableCLAHE:   true,
		CLAHETiles:    8,
		CLAHEClip:     2.0,
		SharpenAmount: 0.45,
	}
}

// Enhance applies light denoising, auto gamma correction, CLAHE contrast enhancement,
// and unsharp-mask sharpening on the Y (luma) channel while preserving Cb/Cr chroma.
func Enhance(img image.Image, opts EnhanceOptions) image.Image {
	if img == nil {
		return nil
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w < 16 || h < 16 {
		return img
	}

	n := w * h
	yCh := make([]float64, n)
	cbCh := make([]float64, n)
	crCh := make([]float64, n)

	var sumY float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r16, g16, b16, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			r := float64(r16 >> 8)
			g := float64(g16 >> 8)
			b := float64(b16 >> 8)

			luma := 0.299*r + 0.587*g + 0.114*b
			cb := -0.168736*r - 0.331264*g + 0.5*b + 128.0
			cr := 0.5*r - 0.418688*g - 0.081312*b + 128.0

			idx := y*w + x
			yCh[idx] = luma
			cbCh[idx] = cb
			crCh[idx] = cr
			sumY += luma
		}
	}

	// 1. Light denoise to suppress high-frequency camera/JPEG grain before contrast & sharpening
	if opts.EnableDenoise {
		yCh = lightDenoise3x3(yCh, w, h)
	}

	// 2. Auto Gamma Correction for underexposed or overexposed photos
	if opts.EnableGamma {
		meanY := sumY / float64(n)
		yCh = autoGammaLUT(yCh, meanY)
	}

	// 3. CLAHE (Contrast Limited Adaptive Histogram Equalization)
	if opts.EnableCLAHE && opts.CLAHEClip > 0 {
		tiles := opts.CLAHETiles
		if tiles <= 0 {
			tiles = 8
		}
		if w < 128 || h < 128 {
			tiles = 4
		}
		yCh = applyCLAHE(yCh, w, h, tiles, tiles, opts.CLAHEClip)
	}

	// 4. Unsharp Mask sharpening to crisp up text edges
	if opts.SharpenAmount > 0 {
		yCh = unsharpMask(yCh, w, h, opts.SharpenAmount)
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			luma := yCh[idx]
			cb := cbCh[idx] - 128.0
			cr := crCh[idx] - 128.0

			r := clampUint8(luma + 1.402*cr)
			g := clampUint8(luma - 0.344136*cb - 0.714136*cr)
			b := clampUint8(luma + 1.772*cb)
			dst.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	return dst
}

func lightDenoise3x3(src []float64, w, h int) []float64 {
	dst := make([]float64, w*h)
	copy(dst, src)
	// Gentle 3x3 smoothing kernel (center weight 8, total weight 20)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			sum := src[(y-1)*w+(x-1)] + 2*src[(y-1)*w+x] + src[(y-1)*w+(x+1)] +
				2*src[y*w+(x-1)] + 8*src[y*w+x] + 2*src[y*w+(x+1)] +
				src[(y+1)*w+(x-1)] + 2*src[(y+1)*w+x] + src[(y+1)*w+(x+1)]
			dst[y*w+x] = sum / 20.0
		}
	}
	return dst
}

func autoGammaLUT(src []float64, meanY float64) []float64 {
	if meanY < 1.0 {
		meanY = 1.0
	} else if meanY > 254.0 {
		meanY = 254.0
	}

	var targetY float64
	switch {
	case meanY < 95.0:
		targetY = 118.0
	case meanY > 185.0:
		targetY = 155.0
	default:
		return src
	}

	gamma := math.Log(targetY/255.0) / math.Log(meanY/255.0)
	if gamma < 0.55 {
		gamma = 0.55
	} else if gamma > 1.65 {
		gamma = 1.65
	}

	var lut [256]float64
	for i := 0; i < 256; i++ {
		lut[i] = 255.0 * math.Pow(float64(i)/255.0, gamma)
	}

	dst := make([]float64, len(src))
	for i, v := range src {
		idx := int(math.Round(v))
		if idx < 0 {
			idx = 0
		} else if idx > 255 {
			idx = 255
		}
		dst[i] = lut[idx]
	}
	return dst
}

func applyCLAHE(src []float64, w, h, tilesX, tilesY int, clipLimit float64) []float64 {
	if tilesX < 2 {
		tilesX = 2
	}
	if tilesY < 2 {
		tilesY = 2
	}

	tileW := float64(w) / float64(tilesX)
	tileH := float64(h) / float64(tilesY)

	// Build clipped & equalized CDF lookup tables for each tile
	cdfs := make([][256]float64, tilesX*tilesY)
	for ty := 0; ty < tilesY; ty++ {
		y0 := int(math.Floor(float64(ty) * tileH))
		y1 := int(math.Floor(float64(ty+1) * tileH))
		if ty == tilesY-1 {
			y1 = h
		}
		for tx := 0; tx < tilesX; tx++ {
			x0 := int(math.Floor(float64(tx) * tileW))
			x1 := int(math.Floor(float64(tx+1) * tileW))
			if tx == tilesX-1 {
				x1 = w
			}

			var hist [256]int
			count := 0
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					bin := int(math.Round(src[y*w+x]))
					if bin < 0 {
						bin = 0
					} else if bin > 255 {
						bin = 255
					}
					hist[bin]++
					count++
				}
			}
			if count == 0 {
				for i := 0; i < 256; i++ {
					cdfs[ty*tilesX+tx][i] = float64(i)
				}
				continue
			}

			// Clip histogram and redistribute excess uniformly
			limit := int(math.Ceil(clipLimit * float64(count) / 256.0))
			if limit < 1 {
				limit = 1
			}
			excess := 0
			for i := 0; i < 256; i++ {
				if hist[i] > limit {
					excess += hist[i] - limit
					hist[i] = limit
				}
			}
			avgInc := excess / 256
			rem := excess % 256
			for i := 0; i < 256; i++ {
				hist[i] += avgInc
			}
			if rem > 0 {
				step := 256 / rem
				if step < 1 {
					step = 1
				}
				for i := 0; i < 256 && rem > 0; i += step {
					hist[i]++
					rem--
				}
			}

			// Build normalized CDF
			cdfMin := -1
			running := 0
			tIdx := ty*tilesX + tx
			for i := 0; i < 256; i++ {
				running += hist[i]
				if cdfMin < 0 && running > 0 {
					cdfMin = running
				}
				if count == cdfMin {
					cdfs[tIdx][i] = float64(i)
				} else {
					val := float64(running-cdfMin) / float64(count-cdfMin) * 255.0
					if val < 0 {
						val = 0
					} else if val > 255 {
						val = 255
					}
					cdfs[tIdx][i] = val
				}
			}
		}
	}

	// Bilinear interpolation across the 4 nearest tile centers
	dst := make([]float64, w*h)
	for y := 0; y < h; y++ {
		fy := (float64(y)+0.5)/tileH - 0.5
		ty0 := int(math.Floor(fy))
		ty1 := ty0 + 1
		wy := fy - float64(ty0)
		if ty0 < 0 {
			ty0 = 0
			ty1 = 0
			wy = 0
		} else if ty1 >= tilesY {
			ty0 = tilesY - 1
			ty1 = tilesY - 1
			wy = 0
		}

		for x := 0; x < w; x++ {
			fx := (float64(x)+0.5)/tileW - 0.5
			tx0 := int(math.Floor(fx))
			tx1 := tx0 + 1
			wx := fx - float64(tx0)
			if tx0 < 0 {
				tx0 = 0
				tx1 = 0
				wx = 0
			} else if tx1 >= tilesX {
				tx0 = tilesX - 1
				tx1 = tilesX - 1
				wx = 0
			}

			bin := int(math.Round(src[y*w+x]))
			if bin < 0 {
				bin = 0
			} else if bin > 255 {
				bin = 255
			}

			v00 := cdfs[ty0*tilesX+tx0][bin]
			v10 := cdfs[ty0*tilesX+tx1][bin]
			v01 := cdfs[ty1*tilesX+tx0][bin]
			v11 := cdfs[ty1*tilesX+tx1][bin]

			top := v00*(1-wx) + v10*wx
			bot := v01*(1-wx) + v11*wx
			dst[y*w+x] = top*(1-wy) + bot*wy
		}
	}
	return dst
}

func unsharpMask(src []float64, w, h int, amount float64) []float64 {
	blurred := gaussianBlur3x3(src, w, h)
	dst := make([]float64, w*h)
	for i := range src {
		v := src[i] + amount*(src[i]-blurred[i])
		if v < 0 {
			v = 0
		} else if v > 255 {
			v = 255
		}
		dst[i] = v
	}
	return dst
}
