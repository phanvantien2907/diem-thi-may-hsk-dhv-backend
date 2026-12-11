package cccd

import (
	"context"
	"log"

	"github.com/hskvinh/backend/internal/cccd/entities"
)

// FallbackExtractor tries the primary extractor (Gemini) first and, when it fails for any
// reason (quota 429, 503 UNAVAILABLE, timeout, bad output...), transparently falls back to a
// secondary extractor (Google Cloud Vision OCR). Nhờ đó thí sinh vẫn quét được giấy tờ khi
// Gemini hết hạn mức, không cần xoay vòng nhiều model Gemini.
type FallbackExtractor struct {
	primary   IdCardExtractor
	secondary IdCardExtractor
}

// NewFallbackExtractor wires the primary (Gemini) and secondary (Cloud Vision) extractors.
// If secondary is nil the wrapper behaves exactly like the primary.
func NewFallbackExtractor(primary, secondary IdCardExtractor) *FallbackExtractor {
	return &FallbackExtractor{primary: primary, secondary: secondary}
}

// Extract runs the primary extractor, then the fallback when the primary fails.
func (f *FallbackExtractor) Extract(ctx context.Context, image entities.PreparedImage, hints []string) (entities.RawExtraction, error) {
	raw, err := f.primary.Extract(ctx, image, hints)
	if err == nil {
		return raw, nil
	}
	if f.secondary == nil {
		return raw, err
	}

	log.Printf("[cccd.extractor] primary extraction failed (%v); falling back to Google Cloud Vision OCR", err)
	raw2, err2 := f.secondary.Extract(ctx, image, hints)
	if err2 == nil {
		log.Printf("[cccd.extractor] Cloud Vision OCR fallback succeeded")
		return raw2, nil
	}
	log.Printf("[cccd.extractor] Cloud Vision OCR fallback also failed: %v", err2)
	// Trả lỗi của Gemini (thường cụ thể hơn: quota/timeout) cho tầng trên.
	return raw, err
}

// ModelName exposes the primary model for cache keys / logs; the fallback is recorded in
// logs so operators can see when Vision was used.
func (f *FallbackExtractor) ModelName() string {
	if named, ok := f.primary.(ModelNamedExtractor); ok {
		return named.ModelName()
	}
	return ""
}
