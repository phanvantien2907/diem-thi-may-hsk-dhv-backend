package preprocess

import (
	"image"
	"image/color"
	"math"
)

type point2D struct {
	x, y float64
}

// CropAndDeskew attempts best-effort ID card detection with 4-corner perspective warp.
// If a confident card quadrilateral is not found, it falls back to small-angle deskew
// based on horizontal edge projection variance. Never crops aggressively when uncertain.
func CropAndDeskew(img image.Image) image.Image {
	if img == nil {
		return nil
	}
	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w < 120 || h < 120 {
		return img
	}

	// Work on a downscaled grayscale copy (max edge 512px) for fast detection in RAM.
	const detectMaxEdge = 512
	scale := 1.0
	dw, dh := w, h
	if w > detectMaxEdge || h > detectMaxEdge {
		if w >= h {
			scale = float64(detectMaxEdge) / float64(w)
		} else {
			scale = float64(detectMaxEdge) / float64(h)
		}
		dw = int(math.Round(float64(w) * scale))
		dh = int(math.Round(float64(h) * scale))
		if dw < 32 {
			dw = 32
		}
		if dh < 32 {
			dh = 32
		}
	}

	gray := downsampleGray(img, dw, dh)
	blurred := gaussianBlur3x3(gray, dw, dh)
	mag := sobelMagnitude(blurred, dw, dh)
	thresh := otsuThreshold(mag)
	if thresh < 15 {
		thresh = 15
	}

	edges := make([]bool, dw*dh)
	for i, v := range mag {
		if v >= thresh {
			edges[i] = true
		}
	}

	// Dilate 3x3 to bridge small gaps along the card border.
	dilated := dilate3x3(edges, dw, dh)

	if quad, ok := detectCardQuad(dilated, dw, dh); ok {
		// Map quad back to original image coordinates and add 2% safety margin from center.
		cx := (quad[0].x + quad[1].x + quad[2].x + quad[3].x) / 4.0 / scale
		cy := (quad[0].y + quad[1].y + quad[2].y + quad[3].y) / 4.0 / scale
		var origQuad [4]point2D
		for i := 0; i < 4; i++ {
			px := quad[i].x / scale
			py := quad[i].y / scale
			px = cx + (px-cx)*1.02
			py = cy + (py-cy)*1.02
			px = math.Max(0, math.Min(float64(w-1), px))
			py = math.Max(0, math.Min(float64(h-1), py))
			origQuad[i] = point2D{x: px, y: py}
		}

		if warped, wOK := perspectiveWarp(img, origQuad); wOK {
			return warped
		}
	}

	// Fallback: small-angle deskew (-12..+12 deg) using horizontal edge projection.
	angle := estimateDeskewAngle(edges, dw, dh)
	if math.Abs(angle) >= 1.0 {
		return rotateBilinear(img, angle)
	}

	return img
}

func downsampleGray(img image.Image, dstW, dstH int) []float64 {
	bounds := img.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	gray := make([]float64, dstW*dstH)
	for y := 0; y < dstH; y++ {
		sy := bounds.Min.Y + (y*srcH)/dstH
		for x := 0; x < dstW; x++ {
			sx := bounds.Min.X + (x*srcW)/dstW
			r, g, b, _ := img.At(sx, sy).RGBA()
			gray[y*dstW+x] = 0.299*float64(r>>8) + 0.587*float64(g>>8) + 0.114*float64(b>>8)
		}
	}
	return gray
}

func gaussianBlur3x3(src []float64, w, h int) []float64 {
	dst := make([]float64, w*h)
	copy(dst, src)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			sum := src[(y-1)*w+(x-1)] + 2*src[(y-1)*w+x] + src[(y-1)*w+(x+1)] +
				2*src[y*w+(x-1)] + 4*src[y*w+x] + 2*src[y*w+(x+1)] +
				src[(y+1)*w+(x-1)] + 2*src[(y+1)*w+x] + src[(y+1)*w+(x+1)]
			dst[y*w+x] = sum / 16.0
		}
	}
	return dst
}

func sobelMagnitude(gray []float64, w, h int) []float64 {
	mag := make([]float64, w*h)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			gx := -gray[(y-1)*w+(x-1)] + gray[(y-1)*w+(x+1)] -
				2*gray[y*w+(x-1)] + 2*gray[y*w+(x+1)] -
				gray[(y+1)*w+(x-1)] + gray[(y+1)*w+(x+1)]
			gy := -gray[(y-1)*w+(x-1)] - 2*gray[(y-1)*w+x] - gray[(y-1)*w+(x+1)] +
				gray[(y+1)*w+(x-1)] + 2*gray[(y+1)*w+x] + gray[(y+1)*w+(x+1)]
			v := math.Hypot(gx, gy) / 4.0
			if v > 255 {
				v = 255
			}
			mag[y*w+x] = v
		}
	}
	return mag
}

func otsuThreshold(mag []float64) float64 {
	var hist [256]int
	for _, v := range mag {
		bin := int(math.Round(v))
		if bin < 0 {
			bin = 0
		} else if bin > 255 {
			bin = 255
		}
		hist[bin]++
	}

	total := float64(len(mag))
	if total == 0 {
		return 30
	}

	var sumAll float64
	for i := 0; i < 256; i++ {
		sumAll += float64(i * hist[i])
	}

	var sumB, wB, maxVar float64
	bestT := 30
	for t := 0; t < 256; t++ {
		wB += float64(hist[t])
		if wB == 0 {
			continue
		}
		wF := total - wB
		if wF == 0 {
			break
		}
		sumB += float64(t * hist[t])
		mB := sumB / wB
		mF := (sumAll - sumB) / wF
		varBetween := wB * wF * (mB - mF) * (mB - mF)
		if varBetween > maxVar {
			maxVar = varBetween
			bestT = t
		}
	}
	return float64(bestT)
}

func dilate3x3(src []bool, w, h int) []bool {
	dst := make([]bool, w*h)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			if src[y*w+x] ||
				src[(y-1)*w+(x-1)] || src[(y-1)*w+x] || src[(y-1)*w+(x+1)] ||
				src[y*w+(x-1)] || src[y*w+(x+1)] ||
				src[(y+1)*w+(x-1)] || src[(y+1)*w+x] || src[(y+1)*w+(x+1)] {
				dst[y*w+x] = true
			}
		}
	}
	return dst
}

func detectCardQuad(edges []bool, w, h int) ([4]point2D, bool) {
	var zero [4]point2D
	visited := make([]bool, w*h)
	totalArea := float64(w * h)

	bestBBoxArea := 0.0
	var bestPts []point2D

	queue := make([]int, 0, 1024)
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			idx := y*w + x
			if !edges[idx] || visited[idx] {
				continue
			}
			visited[idx] = true
			queue = queue[:0]
			queue = append(queue, idx)

			minX, maxX := x, x
			minY, maxY := y, y
			pts := make([]point2D, 0, 256)

			for head := 0; head < len(queue); head++ {
				cur := queue[head]
				cx := cur % w
				cy := cur / w
				pts = append(pts, point2D{x: float64(cx), y: float64(cy)})
				if cx < minX {
					minX = cx
				}
				if cx > maxX {
					maxX = cx
				}
				if cy < minY {
					minY = cy
				}
				if cy > maxY {
					maxY = cy
				}

				for dy := -1; dy <= 1; dy++ {
					ny := cy + dy
					if ny < 0 || ny >= h {
						continue
					}
					for dx := -1; dx <= 1; dx++ {
						if dx == 0 && dy == 0 {
							continue
						}
						nx := cx + dx
						if nx < 0 || nx >= w {
							continue
						}
						nIdx := ny*w + nx
						if edges[nIdx] && !visited[nIdx] {
							visited[nIdx] = true
							queue = append(queue, nIdx)
						}
					}
				}
			}

			bw := maxX - minX + 1
			bh := maxY - minY + 1
			bboxArea := float64(bw * bh)
			// Skip noise or full-frame borders
			if bboxArea < 0.15*totalArea || bboxArea > 0.94*totalArea {
				continue
			}
			// If bbox already spans > 92% of both width and height, no meaningful crop is needed
			if float64(bw) > 0.92*float64(w) && float64(bh) > 0.92*float64(h) {
				continue
			}

			ratio := float64(bw) / float64(bh)
			isLandscapeID := ratio >= 1.15 && ratio <= 2.05
			isPortraitID := ratio >= 0.48 && ratio <= 0.87
			if !isLandscapeID && !isPortraitID {
				continue
			}

			if bboxArea > bestBBoxArea {
				bestBBoxArea = bboxArea
				bestPts = pts
			}
		}
	}

	if len(bestPts) < 40 {
		return zero, false
	}

	// Extract extreme corners: TL (min x+y), TR (max x-y), BR (max x+y), BL (min x-y)
	tl, tr, br, bl := bestPts[0], bestPts[0], bestPts[0], bestPts[0]
	minSum, maxSum := tl.x+tl.y, tl.x+tl.y
	maxDiff, minDiff := tl.x-tl.y, tl.x-tl.y

	for _, p := range bestPts[1:] {
		sum := p.x + p.y
		diff := p.x - p.y
		if sum < minSum {
			minSum = sum
			tl = p
		}
		if sum > maxSum {
			maxSum = sum
			br = p
		}
		if diff > maxDiff {
			maxDiff = diff
			tr = p
		}
		if diff < minDiff {
			minDiff = diff
			bl = p
		}
	}

	quad := [4]point2D{tl, tr, br, bl}
	if !isValidCardQuad(quad, totalArea) {
		return zero, false
	}
	return quad, true
}

func isValidCardQuad(q [4]point2D, totalArea float64) bool {
	// Check convexity via cross products of consecutive edges
	var sign float64
	for i := 0; i < 4; i++ {
		p0 := q[i]
		p1 := q[(i+1)%4]
		p2 := q[(i+2)%4]
		dx1, dy1 := p1.x-p0.x, p1.y-p0.y
		dx2, dy2 := p2.x-p1.x, p2.y-p1.y
		len1 := math.Hypot(dx1, dy1)
		len2 := math.Hypot(dx2, dy2)
		if len1 < 20 || len2 < 20 {
			return false
		}
		cross := dx1*dy2 - dy1*dx2
		if i == 0 {
			sign = cross
		} else if sign*cross <= 0 {
			return false
		}

		// Interior angle check: cos(theta) = dot(-v1, v2) / (len1 * len2)
		cosTheta := (-dx1*dx2 - dy1*dy2) / (len1 * len2)
		if cosTheta < -1 {
			cosTheta = -1
		} else if cosTheta > 1 {
			cosTheta = 1
		}
		angleDeg := math.Acos(cosTheta) * 180.0 / math.Pi
		if angleDeg < 55.0 || angleDeg > 125.0 {
			return false
		}
	}

	// Shoelace area check
	area := 0.0
	for i := 0; i < 4; i++ {
		j := (i + 1) % 4
		area += q[i].x*q[j].y - q[j].x*q[i].y
	}
	area = math.Abs(area) * 0.5
	if area < 0.15*totalArea || area > 0.94*totalArea {
		return false
	}

	// Opposite edge length balance check
	topLen := math.Hypot(q[1].x-q[0].x, q[1].y-q[0].y)
	botLen := math.Hypot(q[2].x-q[3].x, q[2].y-q[3].y)
	leftLen := math.Hypot(q[3].x-q[0].x, q[3].y-q[0].y)
	rightLen := math.Hypot(q[2].x-q[1].x, q[2].y-q[1].y)
	if topLen/botLen > 2.2 || botLen/topLen > 2.2 || leftLen/rightLen > 2.2 || rightLen/leftLen > 2.2 {
		return false
	}

	return true
}

func perspectiveWarp(src image.Image, quad [4]point2D) (*image.RGBA, bool) {
	topW := math.Hypot(quad[1].x-quad[0].x, quad[1].y-quad[0].y)
	botW := math.Hypot(quad[2].x-quad[3].x, quad[2].y-quad[3].y)
	leftH := math.Hypot(quad[3].x-quad[0].x, quad[3].y-quad[0].y)
	rightH := math.Hypot(quad[2].x-quad[1].x, quad[2].y-quad[1].y)

	dstW := int(math.Round((topW + botW) * 0.5))
	dstH := int(math.Round((leftH + rightH) * 0.5))
	if dstW < 80 || dstH < 80 {
		return nil, false
	}

	dstPts := [4]point2D{
		{x: 0, y: 0},
		{x: float64(dstW - 1), y: 0},
		{x: float64(dstW - 1), y: float64(dstH - 1)},
		{x: 0, y: float64(dstH - 1)},
	}

	// Compute inverse homography mapping dstPts -> quad (src)
	hMat, ok := computeHomography(dstPts, quad)
	if !ok {
		return nil, false
	}

	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	for dy := 0; dy < dstH; dy++ {
		for dx := 0; dx < dstW; dx++ {
			fx := float64(dx)
			fy := float64(dy)
			denom := hMat[6]*fx + hMat[7]*fy + hMat[8]
			if math.Abs(denom) < 1e-9 {
				continue
			}
			sx := (hMat[0]*fx + hMat[1]*fy + hMat[2]) / denom
			sy := (hMat[3]*fx + hMat[4]*fy + hMat[5]) / denom
			dst.SetRGBA(dx, dy, sampleBilinear(src, bounds, srcW, srcH, sx, sy))
		}
	}

	return dst, true
}

// computeHomography solves the 8x8 linear system for a projective transform mapping src -> dst.
func computeHomography(src, dst [4]point2D) ([9]float64, bool) {
	var a [8][9]float64
	for i := 0; i < 4; i++ {
		x, y := src[i].x, src[i].y
		u, v := dst[i].x, dst[i].y

		r1 := 2 * i
		a[r1][0] = x
		a[r1][1] = y
		a[r1][2] = 1
		a[r1][6] = -u * x
		a[r1][7] = -u * y
		a[r1][8] = u

		r2 := 2*i + 1
		a[r2][3] = x
		a[r2][4] = y
		a[r2][5] = 1
		a[r2][6] = -v * x
		a[r2][7] = -v * y
		a[r2][8] = v
	}

	// Gaussian elimination with partial pivoting
	for col := 0; col < 8; col++ {
		pivot := col
		maxVal := math.Abs(a[col][col])
		for row := col + 1; row < 8; row++ {
			if val := math.Abs(a[row][col]); val > maxVal {
				maxVal = val
				pivot = row
			}
		}
		if maxVal < 1e-9 {
			return [9]float64{}, false
		}
		if pivot != col {
			a[col], a[pivot] = a[pivot], a[col]
		}

		div := a[col][col]
		for c := col; c < 9; c++ {
			a[col][c] /= div
		}
		for row := 0; row < 8; row++ {
			if row == col {
				continue
			}
			factor := a[row][col]
			if factor == 0 {
				continue
			}
			for c := col; c < 9; c++ {
				a[row][c] -= factor * a[col][c]
			}
		}
	}

	return [9]float64{
		a[0][8], a[1][8], a[2][8],
		a[3][8], a[4][8], a[5][8],
		a[6][8], a[7][8], 1.0,
	}, true
}

func estimateDeskewAngle(edges []bool, w, h int) float64 {
	// Collect edge coordinates in the central 80% region to reduce outer background bias.
	minX, maxX := w/10, (w*9)/10
	minY, maxY := h/10, (h*9)/10
	pts := make([]point2D, 0, 2048)
	cx, cy := float64(w)*0.5, float64(h)*0.5
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			if edges[y*w+x] {
				pts = append(pts, point2D{x: float64(x) - cx, y: float64(y) - cy})
			}
		}
	}
	if len(pts) < 60 {
		return 0
	}

	var bestAngle, bestVar, zeroVar float64
	rowCounts := make([]int, h)

	for deg := -12.0; deg <= 12.0; deg += 0.5 {
		rad := deg * math.Pi / 180.0
		sinA, cosA := math.Sin(rad), math.Cos(rad)
		for i := range rowCounts {
			rowCounts[i] = 0
		}
		for _, p := range pts {
			ry := int(math.Round(p.x*sinA + p.y*cosA + cy))
			if ry >= 0 && ry < h {
				rowCounts[ry]++
			}
		}

		var sum, sqSum float64
		for _, c := range rowCounts {
			fc := float64(c)
			sum += fc
			sqSum += fc * fc
		}
		mean := sum / float64(h)
		variance := (sqSum / float64(h)) - mean*mean
		if deg == 0.0 {
			zeroVar = variance
		}
		if variance > bestVar {
			bestVar = variance
			bestAngle = deg
		}
	}

	// Only deskew if variance improves significantly over 0 degrees.
	if zeroVar > 0 && bestVar < zeroVar*1.05 {
		return 0
	}
	return -bestAngle
}

func rotateBilinear(src image.Image, angleDeg float64) *image.RGBA {
	bounds := src.Bounds()
	srcW, srcH := bounds.Dx(), bounds.Dy()
	rad := angleDeg * math.Pi / 180.0
	cosA := math.Cos(rad)
	sinA := math.Sin(rad)

	// Expand output canvas slightly so corners are never clipped.
	absCos, absSin := math.Abs(cosA), math.Abs(sinA)
	dstW := int(math.Ceil(float64(srcW)*absCos + float64(srcH)*absSin))
	dstH := int(math.Ceil(float64(srcW)*absSin + float64(srcH)*absCos))
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))

	srcCX, srcCY := float64(srcW-1)*0.5, float64(srcH-1)*0.5
	dstCX, dstCY := float64(dstW-1)*0.5, float64(dstH-1)*0.5

	for dy := 0; dy < dstH; dy++ {
		oy := float64(dy) - dstCY
		for dx := 0; dx < dstW; dx++ {
			ox := float64(dx) - dstCX
			sx := ox*cosA + oy*sinA + srcCX
			sy := -ox*sinA + oy*cosA + srcCY
			if sx < 0 || sx >= float64(srcW) || sy < 0 || sy >= float64(srcH) {
				dst.SetRGBA(dx, dy, color.RGBA{R: 255, G: 255, B: 255, A: 255})
				continue
			}
			dst.SetRGBA(dx, dy, sampleBilinear(src, bounds, srcW, srcH, sx, sy))
		}
	}
	return dst
}

func sampleBilinear(src image.Image, bounds image.Rectangle, srcW, srcH int, sx, sy float64) color.RGBA {
	if sx < 0 {
		sx = 0
	} else if sx > float64(srcW-1) {
		sx = float64(srcW - 1)
	}
	if sy < 0 {
		sy = 0
	} else if sy > float64(srcH-1) {
		sy = float64(srcH - 1)
	}

	x0 := int(math.Floor(sx))
	y0 := int(math.Floor(sy))
	x1 := x0 + 1
	y1 := y0 + 1
	if x1 >= srcW {
		x1 = srcW - 1
	}
	if y1 >= srcH {
		y1 = srcH - 1
	}
	fx := sx - float64(x0)
	fy := sy - float64(y0)

	r00, g00, b00, _ := src.At(bounds.Min.X+x0, bounds.Min.Y+y0).RGBA()
	r10, g10, b10, _ := src.At(bounds.Min.X+x1, bounds.Min.Y+y0).RGBA()
	r01, g01, b01, _ := src.At(bounds.Min.X+x0, bounds.Min.Y+y1).RGBA()
	r11, g11, b11, _ := src.At(bounds.Min.X+x1, bounds.Min.Y+y1).RGBA()

	w00 := (1 - fx) * (1 - fy)
	w10 := fx * (1 - fy)
	w01 := (1 - fx) * fy
	w11 := fx * fy

	r := clampUint8(float64(r00>>8)*w00 + float64(r10>>8)*w10 + float64(r01>>8)*w01 + float64(r11>>8)*w11)
	g := clampUint8(float64(g00>>8)*w00 + float64(g10>>8)*w10 + float64(g01>>8)*w01 + float64(g11>>8)*w11)
	b := clampUint8(float64(b00>>8)*w00 + float64(b10>>8)*w10 + float64(b01>>8)*w01 + float64(b11>>8)*w11)

	return color.RGBA{R: r, G: g, B: b, A: 255}
}

func clampUint8(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
