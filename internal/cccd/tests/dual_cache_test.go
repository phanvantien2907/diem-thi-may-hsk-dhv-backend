package tests

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hskvinh/backend/internal/cccd"
	"github.com/hskvinh/backend/internal/cccd/entities"
	"github.com/hskvinh/backend/internal/cccd/enum"
)

type countingMockExtractor struct {
	calls atomic.Int32
	model string
	raw   entities.RawExtraction
}

func (m *countingMockExtractor) ModelName() string {
	if m.model != "" {
		return m.model
	}
	return "gemini-3-flash-preview"
}

func (m *countingMockExtractor) Extract(_ context.Context, _ entities.PreparedImage, _ []string) (entities.RawExtraction, error) {
	m.calls.Add(1)
	return m.raw, nil
}

func mustValidMockRaw(t *testing.T) entities.RawExtraction {
	t.Helper()
	raw, err := cccd.ParseRawExtractionJSON(`{
		"is_id_card": true,
		"all_corners_visible": true,
		"is_screen_photo": false,
		"is_photocopy": false,
		"is_blurry_or_glare": false,
		"card_title": "CĂN CƯỚC CÔNG DÂN",
		"side": "front",
		"id_number": "040200012345",
		"full_name": "NGUYỄN VĂN AN",
		"dob": "15/05/2000",
		"gender": "Nam",
		"nationality": "Việt Nam",
		"home": "TP Vinh, Nghệ An",
		"address": "Phường Hà Huy Tập, TP Vinh, Nghệ An",
		"address_province": "Nghệ An",
		"address_district": "TP Vinh",
		"address_ward": "Phường Hà Huy Tập",
		"address_detail": "",
		"doe": "15/05/2040",
		"uncertain_fields": []
	}`)
	if err != nil {
		t.Fatalf("ParseRawExtractionJSON failed: %v", err)
	}
	return raw
}

func makeTexturedJPEG(t *testing.T, w, h, quality, brightnessOffset int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			// Deterministic horizontal+vertical gradient + stripes so dHash has rich bit entropy
			r := (x*255)/maxInt(w-1, 1) + brightnessOffset
			g := (y*255)/maxInt(h-1, 1) + ((x / 17) % 2 * 40)
			b := ((x + y) * 127) / maxInt(w+h-2, 1)
			img.SetRGBA(x, y, color.RGBA{
				R: clampByte(r),
				G: clampByte(g),
				B: clampByte(b),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatalf("jpeg.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func clampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func fixedToday() time.Time {
	return time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
}

func TestDefaultConfigMaxImageEdge1280(t *testing.T) {
	cfg := cccd.DefaultConfig()
	if cfg.MaxImageEdge != 1280 {
		t.Fatalf("expected DefaultConfig().MaxImageEdge == 1280, got %d", cfg.MaxImageEdge)
	}
}

func TestDualCacheSourceImageHashSkipsGeminiAndForceRescanBypassesCache(t *testing.T) {
	mock := &countingMockExtractor{raw: mustValidMockRaw(t)}
	cfg := cccd.DefaultConfig()
	svc := cccd.NewService(mock, cfg, fixedToday)

	// Two different cropped byte payloads originating from the same source photo
	crop1 := makeTexturedJPEG(t, 480, 300, 88, 0)
	crop2 := makeTexturedJPEG(t, 420, 260, 80, 15)
	if bytes.Equal(crop1, crop2) {
		t.Fatalf("expected distinct cropped byte payloads")
	}

	const accountID int64 = 42
	const sourceHash = "sha256-source-photo-001:front"

	// 1st upload: cache miss -> calls Gemini once
	resp1 := svc.ProcessWithOptions(context.Background(), crop1, "rid-1", cccd.ExtractOptions{
		AccountID:       accountID,
		SourceImageHash: sourceHash,
	})
	if resp1.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on pass 1, got %d (%s)", resp1.ErrorCode, resp1.ErrorMessage)
	}
	if got := mock.calls.Load(); got != 1 {
		t.Fatalf("expected 1 Gemini call after pass 1, got %d", got)
	}

	// 2nd upload (re-cropped bytes, same X-Source-Image-Hash): O(1) source-key hit -> skips Gemini
	resp2 := svc.ProcessWithOptions(context.Background(), crop2, "rid-2", cccd.ExtractOptions{
		AccountID:       accountID,
		SourceImageHash: sourceHash,
	})
	if resp2.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on pass 2 cache hit, got %d (%s)", resp2.ErrorCode, resp2.ErrorMessage)
	}
	if got := mock.calls.Load(); got != 1 {
		t.Fatalf("expected Gemini to be skipped on X-Source-Image-Hash hit (calls=1), got %d", got)
	}

	// Async EnqueueAsyncWithOptions with same source hash also hits fast-path immediately
	rec, err := svc.EnqueueAsyncWithOptions(accountID, crop2, "rid-async-hit", cccd.ExtractOptions{
		AccountID:       accountID,
		SourceImageHash: sourceHash,
	})
	if err != nil {
		t.Fatalf("EnqueueAsyncWithOptions failed: %v", err)
	}
	if rec.Status != enum.JobStatusCompleted {
		t.Fatalf("expected async fast-path hit to return JobStatusCompleted, got %s", rec.Status)
	}
	if got := mock.calls.Load(); got != 1 {
		t.Fatalf("expected async fast-path hit to skip Gemini (calls=1), got %d", got)
	}

	// 3rd upload with X-Force-Rescan: true -> bypasses cache and invokes Gemini
	resp3 := svc.ProcessWithOptions(context.Background(), crop2, "rid-3", cccd.ExtractOptions{
		AccountID:       accountID,
		SourceImageHash: sourceHash,
		ForceRescan:     true,
	})
	if resp3.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on force rescan, got %d (%s)", resp3.ErrorCode, resp3.ErrorMessage)
	}
	if got := mock.calls.Load(); got != 2 {
		t.Fatalf("expected X-Force-Rescan: true to bypass cache (calls=2), got %d", got)
	}
}

func TestDualCachePerceptualDHashFallbackSameAccountOnly(t *testing.T) {
	mock := &countingMockExtractor{raw: mustValidMockRaw(t)}
	cfg := cccd.DefaultConfig()
	svc := cccd.NewService(mock, cfg, fixedToday)

	// Same visual card re-encoded at different JPEG quality -> different SHA-256 bytes, Hamming distance <= 4
	imgA := makeTexturedJPEG(t, 480, 300, 92, 0)
	imgB := makeTexturedJPEG(t, 480, 300, 75, 0)
	if bytes.Equal(imgA, imgB) {
		t.Fatalf("expected different JPEG byte streams")
	}

	hA, okA := cccd.ComputeDHashFromBytes(imgA)
	hB, okB := cccd.ComputeDHashFromBytes(imgB)
	if !okA || !okB {
		t.Fatalf("ComputeDHashFromBytes failed")
	}
	if dist := cccd.HammingDistance64(hA, hB); dist > cccd.MaxDHashHammingDistance {
		t.Fatalf("expected Hamming distance <= %d for re-encoded same image, got %d", cccd.MaxDHashHammingDistance, dist)
	}

	// 1st upload for account 99 (no SourceImageHash) -> invokes Gemini
	resp1 := svc.ProcessWithOptions(context.Background(), imgA, "rid-dh-1", cccd.ExtractOptions{
		AccountID: 99,
	})
	if resp1.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on pass 1, got %d", resp1.ErrorCode)
	}
	if got := mock.calls.Load(); got != 1 {
		t.Fatalf("expected 1 Gemini call, got %d", got)
	}

	// 2nd upload for SAME account 99 with re-encoded bytes and NO SourceImageHash -> dHash cache hit!
	resp2 := svc.ProcessWithOptions(context.Background(), imgB, "rid-dh-2", cccd.ExtractOptions{
		AccountID: 99,
	})
	if resp2.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on dHash hit, got %d", resp2.ErrorCode)
	}
	if got := mock.calls.Load(); got != 1 {
		t.Fatalf("expected perceptual dHash cache hit to skip Gemini (calls=1), got %d", got)
	}

	// 3rd upload for DIFFERENT account 100 with imgB -> must NOT hit account 99's dHash cache
	resp3 := svc.ProcessWithOptions(context.Background(), imgB, "rid-dh-3", cccd.ExtractOptions{
		AccountID: 100,
	})
	if resp3.ErrorCode != 0 {
		t.Fatalf("expected ErrorCode=0 on account 100 pass, got %d", resp3.ErrorCode)
	}
	if got := mock.calls.Load(); got != 2 {
		t.Fatalf("expected different account to miss dHash cache (calls=2), got %d", got)
	}
}
