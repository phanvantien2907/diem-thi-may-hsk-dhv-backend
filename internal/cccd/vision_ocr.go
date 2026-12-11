package cccd

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"

	vision "cloud.google.com/go/vision/apiv1"
	"google.golang.org/api/option"
	visionpb "google.golang.org/genproto/googleapis/cloud/vision/v1"

	"github.com/hskvinh/backend/internal/cccd/entities"
)

// VisionOCRExtractor reads an ID card with Google Cloud Vision (DOCUMENT_TEXT_DETECTION) and
// maps the raw text into the same RawExtraction schema the Gemini prompt returns.
//
// Đây là "phao cứu sinh" khi Gemini hết quota / 503 / timeout: Vision OCR không tốn quota
// Gemini và chỉ cần credentials đã cấu hình trong GOOGLE_CLOUD_CREDENTIALS_PATH.
type VisionOCRExtractor struct {
	client *vision.ImageAnnotatorClient
}

// NewVisionOCRExtractor creates a Vision-backed extractor from a service account JSON key.
func NewVisionOCRExtractor(ctx context.Context, credentialsPath string) (*VisionOCRExtractor, error) {
	if strings.TrimSpace(credentialsPath) == "" {
		return nil, fmt.Errorf("google cloud credentials path is required")
	}
	client, err := vision.NewImageAnnotatorClient(ctx, option.WithCredentialsFile(credentialsPath))
	if err != nil {
		return nil, fmt.Errorf("cccd: create vision client: %w", err)
	}
	return &VisionOCRExtractor{client: client}, nil
}

// Extract runs text detection on the prepared image and parses ID card fields.
func (v *VisionOCRExtractor) Extract(ctx context.Context, image entities.PreparedImage, _ []string) (entities.RawExtraction, error) {
	if v == nil || v.client == nil {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ chưa được cấu hình")
	}
	resp, err := v.client.AnnotateImage(ctx, &visionpb.AnnotateImageRequest{
		Image: &visionpb.Image{Content: image.Data},
		Features: []*visionpb.Feature{
			{Type: visionpb.Feature_DOCUMENT_TEXT_DETECTION, MaxResults: 1},
		},
	})
	if err != nil {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ đang lỗi hoặc quá tải", err)
	}
	if annErr := resp.GetError(); annErr != nil && annErr.GetCode() != 0 {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ đang lỗi hoặc quá tải", fmt.Errorf("%s", annErr.GetMessage()))
	}
	text := strings.TrimSpace(resp.GetFullTextAnnotation().GetText())
	if text == "" {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeCardNotFound, "Không tìm thấy giấy tờ tùy thân trong ảnh")
	}
	log.Printf("[cccd.vision] Cloud Vision OCR fallback extracted %d chars", len(text))
	return ParseCCCDTextToRaw(text), nil
}

// ModelName identifies this extractor in cache keys / logs.
func (v *VisionOCRExtractor) ModelName() string { return "google-cloud-vision-ocr" }

// Close releases the Vision client.
func (v *VisionOCRExtractor) Close() error {
	if v == nil || v.client == nil {
		return nil
	}
	return v.client.Close()
}

var (
	cccdIDRe   = regexp.MustCompile(`\b\d{12}\b|\b\d{9}\b`)
	cccdDateRe = regexp.MustCompile(`\b(\d{2})[/\-. ](\d{2})[/\-. ](\d{4})\b`)
)

// ParseCCCDTextToRaw converts raw OCR text (CCCD/CMND front or back) into the RawExtraction
// schema. Heuristic nhưng bám đúng bố cục thẻ: dòng nhãn "Họ, chữ đệm và tên", "Ngày sinh",
// "Giới tính", "Quốc tịch", "Nơi cư trú", "Nơi đăng ký khai sinh", "Ngày, tháng, năm cấp"...
func ParseCCCDTextToRaw(text string) entities.RawExtraction {
	raw := entities.RawExtraction{IsIDCard: true, AllCornersVisible: true, Side: stringPtr("front")}
	lines := normalizeOCRLines(text)

	joined := strings.Join(lines, "\n")
	lower := strings.ToLower(joined)

	// Side: mặt sau có "nơi cư trú"/"place of residence" hoặc "có giá trị đến".
	if strings.Contains(lower, "nơi cư trú") && !strings.Contains(lower, "căn cước") {
		raw.Side = stringPtr("back")
	}

	if id := cccdIDRe.FindString(joined); id != "" {
		raw.ID = stringPtr(id)
	}

	raw.Name = findValueAfterLabel(lines, "họ, chữ đệm và tên khai sinh", "họ và tên", "full name")
	raw.DOB = findDateAfterLabel(lines, "ngày, tháng, năm sinh", "ngày sinh", "date of birth")
	raw.Sex = findValueAfterLabel(lines, "giới tính", "sex")
	raw.Nationality = findValueAfterLabel(lines, "quốc tịch", "nationality")
	raw.Ethnicity = findValueAfterLabel(lines, "dân tộc", "ethnicity")
	raw.Religion = findValueAfterLabel(lines, "tôn giáo", "religion")

	raw.Home = findValueAfterLabel(lines, "nơi đăng ký khai sinh", "quê quán", "place of birth")
	raw.Address = findValueAfterLabel(lines, "nơi cư trú", "place of residence")
	raw.IssueDate = findDateAfterLabel(lines, "ngày, tháng, năm cấp", "ngày cấp", "date of issue")
	raw.DOE = findDateAfterLabel(lines, "có giá trị đến", "ngày, tháng, năm hết hạn", "date of expiry")
	raw.IssueLoc = findValueAfterLabel(lines, "nơi cấp", "place of issue")

	// Nếu không tìm thấy số định danh, vẫn coi là thẻ nếu có tiêu đề CĂN CƯỚC/CÔNG DÂN.
	if raw.ID == nil && !strings.Contains(lower, "căn cước") && !strings.Contains(lower, "identity card") &&
		!strings.Contains(lower, "chứng minh") {
		raw.IsIDCard = false
	}
	return raw
}

// normalizeOCRLines splits text into trimmed, non-empty lines (Vision returns one token per line
// for cards, so labels and values usually land on separate lines).
func normalizeOCRLines(text string) []string {
	rawLines := strings.Split(text, "\n")
	out := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		clean := strings.Join(strings.Fields(l), " ")
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

// findValueAfterLabel looks for a label line and returns the value on the same or next line.
func findValueAfterLabel(lines []string, labels ...string) *string {
	for i, line := range lines {
		lowerLine := strings.ToLower(line)
		for _, label := range labels {
			idx := strings.Index(lowerLine, label)
			if idx < 0 {
				continue
			}
			// Value cùng dòng (sau dấu ':' hoặc khoảng trắng).
			rest := strings.TrimSpace(line[idx+len(label):])
			rest = strings.TrimLeft(rest, ":.- ")
			if rest != "" && !isLabelLike(rest) {
				return stringPtr(rest)
			}
			// Value ở dòng kế tiếp.
			if i+1 < len(lines) && !isLabelLike(lines[i+1]) {
				return stringPtr(lines[i+1])
			}
		}
	}
	return nil
}

// findDateAfterLabel returns a dd/mm/yyyy date following the label (same or next line).
func findDateAfterLabel(lines []string, labels ...string) *string {
	if v := findValueAfterLabel(lines, labels...); v != nil {
		if m := cccdDateRe.FindStringSubmatch(*v); m != nil {
			return stringPtr(fmt.Sprintf("%s/%s/%s", m[1], m[2], m[3]))
		}
	}
	return nil
}

// isLabelLike reports whether a line looks like the English translation of a label.
func isLabelLike(line string) bool {
	lower := strings.ToLower(line)
	known := []string{"full name", "date of birth", "sex", "nationality", "place of residence",
		"place of birth", "date of issue", "date of expiry", "place of issue", "ethnicity",
		"religion", "personal identification number", "identity card", "căn cước", "công dân"}
	for _, k := range known {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

func stringPtr(s string) *string {
	clean := strings.TrimSpace(s)
	if clean == "" {
		return nil
	}
	return &clean
}
