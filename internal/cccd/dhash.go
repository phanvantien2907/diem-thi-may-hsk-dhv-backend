package cccd

import (
	"bytes"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math/bits"
)

// MaxDHashHammingDistance is the maximum bit difference (out of 64 bits) treated as the same card.
const MaxDHashHammingDistance = 4

// ComputeDHash computes a fast 64-bit horizontal difference hash (dHash) over an image.
// The image is sampled onto a 9x8 grayscale grid; bit (y*8+x) is 1 iff luma(x,y) > luma(x+1,y).
func ComputeDHash(img image.Image) uint64 {
	if img == nil {
		return 0
	}
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	if w <= 0 || h <= 0 {
		return 0
	}

	var gray [8][9]uint32
	for y := 0; y < 8; y++ {
		sy := b.Min.Y + (y*h+h/2)/8
		if sy >= b.Max.Y {
			sy = b.Max.Y - 1
		}
		for x := 0; x < 9; x++ {
			sx := b.Min.X + (x*w+w/2)/9
			if sx >= b.Max.X {
				sx = b.Max.X - 1
			}
			r, g, bl, _ := img.At(sx, sy).RGBA()
			// ITU-R BT.601 luma scaled to 16-bit
			gray[y][x] = (299*r + 587*g + 114*bl) / 1000
		}
	}

	var hash uint64
	var bit uint
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if gray[y][x] > gray[y][x+1] {
				hash |= 1 << bit
			}
			bit++
		}
	}
	return hash
}

// ComputeDHashFromBytes decodes raw JPEG/PNG bytes in memory and returns its 64-bit dHash.
func ComputeDHashFromBytes(raw []byte) (uint64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return 0, false
	}
	return ComputeDHash(img), true
}

// HammingDistance64 returns the number of differing bits between two 64-bit perceptual hashes.
func HammingDistance64(a, b uint64) int {
	return bits.OnesCount64(a ^ b)
}
