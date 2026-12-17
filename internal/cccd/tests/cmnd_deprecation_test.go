package tests

import (
	"context"
	"testing"
	"time"

	"github.com/hskvinh/backend/internal/cccd"
	"github.com/hskvinh/backend/internal/cccd/entities"
	"github.com/hskvinh/backend/internal/cccd/enum"
)

func TestCMNDDeprecation_RejectsAllLegacyCMNDVariantsWithZeroPII(t *testing.T) {
	imgBytes := makeTexturedJPEG(t, 1200, 760, 88, 0)

	cases := []struct {
		name string
		raw  entities.RawExtraction
	}{
		{
			name: "cmnd_09_front",
			raw:  rawCMNDFront(),
		},
		{
			name: "cmnd_12_front",
			raw: rawCMNDFront(func(r *entities.RawExtraction) {
				r.CardTitle = strPtr("GIẤY CHỨNG MINH NHÂN DÂN")
				r.ID = strPtr("040095001234")
			}),
		},
		{
			name: "old_back (legacy CMND back)",
			raw:  rawCMNDBack(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext := &countingMockExtractor{raw: tc.raw}
			svc := cccd.NewService(ext, cccd.DefaultConfig(), func() time.Time { return testToday })

			resp := svc.ProcessWithOptions(context.Background(), imgBytes, "rid-"+tc.name, cccd.ExtractOptions{
				AccountID: 101,
			})
			if resp.ErrorCode != int(cccd.ErrCodeDocumentExpired) {
				t.Fatalf("expected errorCode=%d, got %d (msg=%q)", cccd.ErrCodeDocumentExpired, resp.ErrorCode, resp.ErrorMessage)
			}
			if resp.ErrorMessage != cccd.MsgDocumentExpired {
				t.Fatalf("expected errorMessage=%q, got %q", cccd.MsgDocumentExpired, resp.ErrorMessage)
			}
			if len(resp.Data) != 0 {
				t.Fatalf("expected zero PII data on rejected CMND, got %d items", len(resp.Data))
			}
		})
	}
}

func TestCMNDDeprecation_NegativeCachePreventsSpamTokenBurn(t *testing.T) {
	imgBytes := makeTexturedJPEG(t, 1200, 760, 88, 0)
	imgReencoded := makeTexturedJPEG(t, 1200, 760, 75, 1) // slightly re-encoded spam upload (same dHash)
	ext := &countingMockExtractor{raw: rawCMNDFront()}
	svc := cccd.NewService(ext, cccd.DefaultConfig(), func() time.Time { return testToday })

	opts := cccd.ExtractOptions{
		AccountID:       202,
		SourceImageHash: "sha256-cmnd-spam-source-001",
	}

	// 1st upload: invokes extractor once, rejects with errorCode=24, and stores negative cache (zero PII).
	resp1 := svc.ProcessWithOptions(context.Background(), imgBytes, "rid-spam-1", opts)
	if resp1.ErrorCode != int(cccd.ErrCodeDocumentExpired) || len(resp1.Data) != 0 {
		t.Fatalf("first upload: expected errorCode=24 and empty data, got code=%d len=%d", resp1.ErrorCode, len(resp1.Data))
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected 1 extractor call after first upload, got %d", got)
	}

	// 2nd upload (exact same image): MUST hit Dual-Key negative cache and spend 0 AI tokens.
	resp2 := svc.ProcessWithOptions(context.Background(), imgBytes, "rid-spam-2", opts)
	if resp2.ErrorCode != int(cccd.ErrCodeDocumentExpired) || resp2.ErrorMessage != cccd.MsgDocumentExpired || len(resp2.Data) != 0 {
		t.Fatalf("second upload: expected cached errorCode=24 and empty data, got code=%d msg=%q len=%d", resp2.ErrorCode, resp2.ErrorMessage, len(resp2.Data))
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected extractor NOT to be called again on spam re-upload (Dual-Key negative cache hit), got %d calls", got)
	}

	// 3rd upload (re-encoded / slightly cropped image with no SourceImageHash): MUST hit perceptual dHash negative cache!
	resp3 := svc.ProcessWithOptions(context.Background(), imgReencoded, "rid-spam-3", cccd.ExtractOptions{AccountID: 202})
	if resp3.ErrorCode != int(cccd.ErrCodeDocumentExpired) || len(resp3.Data) != 0 {
		t.Fatalf("third upload (dHash): expected cached errorCode=24 and empty data, got code=%d len=%d", resp3.ErrorCode, len(resp3.Data))
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected extractor NOT to be called on visually identical CMND re-upload (dHash negative cache hit), got %d calls", got)
	}

	// 4th upload (async fast-path): MUST return JobStatusFailed with errorCode=24 immediately and spend 0 AI tokens.
	rec, err := svc.EnqueueAsyncWithOptions(202, imgBytes, "rid-spam-async", opts)
	if err != nil {
		t.Fatalf("EnqueueAsyncWithOptions unexpected error: %v", err)
	}
	if rec.Status != enum.JobStatusFailed {
		t.Fatalf("expected async fast-path negative cache hit status=failed, got %s", rec.Status)
	}
	if rec.ErrorCode != int(cccd.ErrCodeDocumentExpired) {
		t.Fatalf("expected async fast-path errorCode=24, got %d", rec.ErrorCode)
	}
	if rec.Error == nil || *rec.Error != cccd.MsgDocumentExpired {
		t.Fatalf("expected async fast-path error=%q, got %v", cccd.MsgDocumentExpired, rec.Error)
	}
	if rec.Result != nil {
		t.Fatalf("expected nil Result on negative-cached expired CMND job")
	}
	if got := ext.calls.Load(); got != 1 {
		t.Fatalf("expected extractor NOT to be called on async fast-path negative cache hit, got %d calls", got)
	}
}

func TestCMNDDeprecation_ValidCCCDAndCanCuoc2023StillSucceed(t *testing.T) {
	imgBytes := makeTexturedJPEG(t, 1200, 760, 88, 0)

	cases := []struct {
		name     string
		raw      entities.RawExtraction
		wantType enum.CardTypeDetail
	}{
		{
			name:     "cccd_12_front",
			raw:      rawCCCDFront(),
			wantType: cccd.CardDetailCCCD12Front,
		},
		{
			name:     "can_cuoc_2023_front",
			raw:      rawCanCuocFront(),
			wantType: cccd.CardDetailCanCuoc2023Front,
		},
		{
			name: "can_cuoc_2023_back",
			raw: rawCMNDBack(func(r *entities.RawExtraction) {
				r.Ethnicity = nil
				r.Religion = nil
				r.IssueLoc = strPtr("BỘ CÔNG AN")
				r.Address = strPtr("Khối 5, Phường Trường Thi, TP. Vinh, Nghệ An")
				r.DOE = strPtr("15/08/2035")
			}),
			wantType: cccd.CardDetailCanCuoc2023Back,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext := &countingMockExtractor{raw: tc.raw}
			svc := cccd.NewService(ext, cccd.DefaultConfig(), func() time.Time { return testToday })

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			resp := svc.ProcessWithOptions(ctx, imgBytes, "rid-ok-"+tc.name, cccd.ExtractOptions{AccountID: 303})
			if resp.ErrorCode != 0 {
				t.Fatalf("expected errorCode=0 for %s, got %d (%s)", tc.name, resp.ErrorCode, resp.ErrorMessage)
			}
			if len(resp.Data) != 1 || resp.Data[0].TypeNew != tc.wantType {
				t.Fatalf("expected type_new=%s, got data=%+v", tc.wantType, resp.Data)
			}
		})
	}
}
