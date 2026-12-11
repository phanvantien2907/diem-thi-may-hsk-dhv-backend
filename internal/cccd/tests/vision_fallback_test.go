package tests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hskvinh/backend/internal/cccd"
	"github.com/hskvinh/backend/internal/cccd/entities"
)

type stubExtractor struct {
	raw   entities.RawExtraction
	err   error
	calls int
}

func (s *stubExtractor) Extract(context.Context, entities.PreparedImage, []string) (entities.RawExtraction, error) {
	s.calls++
	return s.raw, s.err
}

func strPtrTest(v string) *string { return &v }

// TestFallbackExtractor_FallsBackToVisionOnGeminiFailure: Gemini lỗi (quota/503/timeout)
// phải chuyển sang Cloud Vision OCR thay vì trả lỗi cho thí sinh.
func TestFallbackExtractor_FallsBackToVisionOnGeminiFailure(t *testing.T) {
	primary := &stubExtractor{err: cccd.NewPipelineError(cccd.ErrCodeQuotaExhausted, "hết hạn mức")}
	secondary := &stubExtractor{raw: entities.RawExtraction{IsIDCard: true, AllCornersVisible: true, ID: strPtrTest("040203000001")}}

	ext := cccd.NewFallbackExtractor(primary, secondary)
	raw, err := ext.Extract(context.Background(), entities.PreparedImage{Data: []byte("img")}, nil)
	if err != nil {
		t.Fatalf("expected fallback success, got %v", err)
	}
	if raw.ID == nil || *raw.ID != "040203000001" {
		t.Fatalf("unexpected raw extraction: %+v", raw)
	}
	if primary.calls != 1 || secondary.calls != 1 {
		t.Fatalf("expected 1 primary + 1 secondary call, got %d/%d", primary.calls, secondary.calls)
	}
}

// TestFallbackExtractor_PrimarySuccessSkipsVision: Gemini thành công thì không gọi Vision.
func TestFallbackExtractor_PrimarySuccessSkipsVision(t *testing.T) {
	primary := &stubExtractor{raw: entities.RawExtraction{IsIDCard: true, AllCornersVisible: true}}
	secondary := &stubExtractor{}

	ext := cccd.NewFallbackExtractor(primary, secondary)
	if _, err := ext.Extract(context.Background(), entities.PreparedImage{Data: []byte("img")}, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if secondary.calls != 0 {
		t.Fatalf("expected Vision not to be called, got %d calls", secondary.calls)
	}
}

// TestFallbackExtractor_BothFailReturnsPrimaryError: cả hai lỗi -> trả lỗi Gemini (chi tiết hơn).
func TestFallbackExtractor_BothFailReturnsPrimaryError(t *testing.T) {
	primary := &stubExtractor{err: cccd.NewPipelineError(cccd.ErrCodeQuotaExhausted, "hết hạn mức")}
	secondary := &stubExtractor{err: errors.New("vision down")}

	ext := cccd.NewFallbackExtractor(primary, secondary)
	_, err := ext.Extract(context.Background(), entities.PreparedImage{Data: []byte("img")}, nil)
	var pErr *cccd.PipelineError
	if !errors.As(err, &pErr) || pErr.Code != cccd.ErrCodeQuotaExhausted {
		t.Fatalf("expected the primary (quota) error, got %v", err)
	}
}

// TestParseCCCDTextToRaw_FrontCard: parse text OCR mặt trước CCCD.
func TestParseCCCDTextToRaw_FrontCard(t *testing.T) {
	text := `CỘNG HÒA XÃ HỘI CHỦ NGHĨA VIỆT NAM
CĂN CƯỚC
IDENTITY CARD
Số định danh cá nhân / Personal identification number
040087034824
Họ, chữ đệm và tên khai sinh / Full name
HOÀNG MINH TRUNG
Ngày, tháng, năm sinh / Date of birth
24/09/1987
Giới tính / Sex
Nam
Quốc tịch / Nationality
Việt Nam
Dân tộc / Ethnicity
Kinh
Tôn giáo / Religion
Không`

	raw := cccd.ParseCCCDTextToRaw(text)
	if !raw.IsIDCard {
		t.Fatal("expected is_id_card=true")
	}
	if raw.ID == nil || *raw.ID != "040087034824" {
		t.Fatalf("id = %v, want 040087034824", raw.ID)
	}
	if raw.Name == nil || *raw.Name != "HOÀNG MINH TRUNG" {
		t.Fatalf("name = %v", raw.Name)
	}
	if raw.DOB == nil || *raw.DOB != "24/09/1987" {
		t.Fatalf("dob = %v", raw.DOB)
	}
	if raw.Sex == nil || !strings.EqualFold(*raw.Sex, "Nam") {
		t.Fatalf("sex = %v", raw.Sex)
	}
	if raw.Nationality == nil || *raw.Nationality != "Việt Nam" {
		t.Fatalf("nationality = %v", raw.Nationality)
	}
}

// TestParseCCCDTextToRaw_BackCard: parse text OCR mặt sau CCCD (ngày cấp/nơi cấp/nơi cư trú).
func TestParseCCCDTextToRaw_BackCard(t *testing.T) {
	text := `Nơi cư trú / Place of residence
Khối Tân Tiến, Hưng Bình, Vinh, Nghệ An
Nơi đăng ký khai sinh / Place of birth
Quảng Trung, Vinh, Nghệ An
Ngày, tháng, năm cấp / Date of issue
28/10/2024
Ngày, tháng, năm hết hạn / Date of expiry
24/09/2027
BỘ CÔNG AN`

	raw := cccd.ParseCCCDTextToRaw(text)
	if raw.Address == nil || !strings.Contains(*raw.Address, "Khối Tân Tiến") {
		t.Fatalf("address = %v", raw.Address)
	}
	if raw.Home == nil || !strings.Contains(*raw.Home, "Quảng Trung") {
		t.Fatalf("home = %v", raw.Home)
	}
	if raw.IssueDate == nil || *raw.IssueDate != "28/10/2024" {
		t.Fatalf("issue_date = %v", raw.IssueDate)
	}
	if raw.DOE == nil || *raw.DOE != "24/09/2027" {
		t.Fatalf("doe = %v", raw.DOE)
	}
}

// TestParseCCCDTextToRaw_NotACard: text không liên quan -> is_id_card=false.
func TestParseCCCDTextToRaw_NotACard(t *testing.T) {
	raw := cccd.ParseCCCDTextToRaw("Hóa đơn tiền điện tháng 12\nSố tiền: 500.000 VNĐ")
	if raw.IsIDCard {
		t.Fatal("expected is_id_card=false for a non-card text")
	}
}
