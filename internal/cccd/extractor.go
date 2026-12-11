package cccd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hskvinh/backend/internal/cccd/entities"
)

// DefaultGeminiVisionModel is the default Google AI Studio multimodal model for OCR extraction.
const DefaultGeminiVisionModel = "gemini-3-flash-preview"

// IdCardExtractor defines the interface for OCR/LLM extraction providers.
type IdCardExtractor interface {
	Extract(ctx context.Context, image entities.PreparedImage, hints []string) (entities.RawExtraction, error)
}

// ModelNamedExtractor is an optional interface implemented by extractors that expose their active model identifier.
type ModelNamedExtractor interface {
	ModelName() string
}

var retryableHTTPStatuses = map[int]bool{
	http.StatusTooManyRequests:     true, // 429
	http.StatusInternalServerError: true, // 500
	http.StatusBadGateway:          true, // 502
	http.StatusServiceUnavailable:  true, // 503
	http.StatusGatewayTimeout:      true, // 504
}

// retiredGeminiModels maps legacy Google AI Studio model IDs that return 404 Not Found
// for new API keys to the active production model (gemini-3-flash-preview).
var retiredGeminiModels = map[string]bool{
	"gemini-2.0-flash":        true,
	"gemini-2.0-flash-exp":    true,
	"gemini-2.5-flash":        true,
	"gemini-2.5-flash-lite":   true,
	"gemini-1.5-flash":        true,
	"gemini-1.5-flash-latest": true,
	"gemini-1.5-pro":          true,
	"gemini-1.5-pro-latest":   true,
}

// defaultFallbackGeminiModels lists standard Google AI Studio Vision-capable models
// tried automatically if the configured model returns HTTP 404 Not Found.
// Danh sách xoay vòng mặc định. Quota Google AI Studio tính theo TỪNG model
// (RPM/TPM/RPD riêng), nên khi model chính hết hạn mức/rate limit thì xoay sang model kế.
// Các model "flash-lite" có RPD cao hơn (vd 500/ngày) nên được ưu tiên sau model chính.
// Mặc định KHÔNG xoay vòng model Gemini: khi Gemini lỗi, hệ thống fallback sang
// Google Cloud Vision OCR (xem FallbackExtractor). Danh sách này chỉ dùng khi operator
// chủ động cấu hình GEMINI_FALLBACK_MODELS.
var defaultFallbackGeminiModels = []string{}

// NormalizeGeminiModelName cleans whitespace, quotes, and accidental "models/" prefixes
// so endpoint URLs never become /v1beta/models/models/<name>:generateContent (404).
func NormalizeGeminiModelName(raw string) string {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.Trim(cleaned, "\"'`")
	cleaned = strings.TrimSpace(cleaned)
	cleaned = strings.TrimPrefix(cleaned, "models/")
	cleaned = strings.TrimSuffix(cleaned, ":generateContent")
	if cleaned == "" {
		return DefaultGeminiVisionModel
	}
	return cleaned
}

func resolveActiveModelName(raw string) string {
	norm := NormalizeGeminiModelName(raw)
	if retiredGeminiModels[norm] {
		return DefaultGeminiVisionModel
	}
	return norm
}

func buildCandidateModelList(primary string, fallbacks []string) []string {
	seen := make(map[string]struct{}, len(fallbacks)+1)
	out := make([]string, 0, len(fallbacks)+1)

	add := func(m string) {
		norm := NormalizeGeminiModelName(m)
		if norm == "" {
			return
		}
		if _, exists := seen[norm]; exists {
			return
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}

	add(primary)
	for _, fb := range fallbacks {
		add(fb)
	}
	return out
}

// GeminiExtractor calls the Google Gemini generateContent REST endpoint with structured JSON output.
type GeminiExtractor struct {
	mu             sync.RWMutex
	apiKey         string
	model          string
	fallbackModels []string
	maxRetries     int
	httpClient     *http.Client
	baseURL        string
	// quotaCooldown is the short pause applied to a model after a 429 rate-limit (per-minute).
	// Daily quota blocks last until Google's midnight-Pacific reset.
	quotaCooldown time.Duration
	// quotaBlocks maps model -> blockedUntil. Google quota is per-model, so on 429 we rotate
	// to another model instead of failing the whole request.
	quotaBlocks map[string]time.Time
}

// NewGeminiExtractor constructs a GeminiExtractor from Config.
func NewGeminiExtractor(cfg Config) (*GeminiExtractor, error) {
	if strings.TrimSpace(cfg.GeminiAPIKey) == "" {
		return nil, errors.New("cccd: missing GEMINI_API_KEY")
	}
	model := resolveActiveModelName(cfg.GeminiModel)
	timeout := time.Duration(cfg.GeminiTimeoutSec * float64(time.Second))
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	retries := cfg.GeminiMaxRetries
	if retries < 0 {
		retries = 0
	}
	quotaCooldown := time.Duration(cfg.GeminiQuotaCooldownSec * float64(time.Second))
	if quotaCooldown <= 0 {
		quotaCooldown = 5 * time.Minute
	}
	fallbacks := cfg.GeminiFallbackModels
	if len(fallbacks) == 0 {
		fallbacks = defaultFallbackGeminiModels
	}
	return &GeminiExtractor{
		apiKey:         strings.TrimSpace(cfg.GeminiAPIKey),
		model:          model,
		fallbackModels: buildCandidateModelList(model, fallbacks),
		maxRetries:     retries,
		httpClient:     &http.Client{Timeout: timeout},
		baseURL:        "https://generativelanguage.googleapis.com/v1beta/models",
		quotaCooldown:  quotaCooldown,
		quotaBlocks:    make(map[string]time.Time),
	}, nil
}

// SetBaseURL overrides the Google AI Studio base URL (used in unit tests).
func (g *GeminiExtractor) SetBaseURL(baseURL string) {
	g.mu.Lock()
	g.baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	g.mu.Unlock()
}

// SetHTTPClient overrides the HTTP client (used in unit tests).
func (g *GeminiExtractor) SetHTTPClient(client *http.Client) {
	if client == nil {
		return
	}
	g.mu.Lock()
	g.httpClient = client
	g.mu.Unlock()
}

// ModelName returns the active Gemini model name used by this extractor.
func (g *GeminiExtractor) ModelName() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.model
}

func (g *GeminiExtractor) getCandidateModels() []string {
	g.mu.RLock()
	active := g.model
	fbs := g.fallbackModels
	g.mu.RUnlock()
	return buildCandidateModelList(active, fbs)
}

func (g *GeminiExtractor) setActiveModel(model string) {
	norm := NormalizeGeminiModelName(model)
	if norm == "" {
		return
	}
	g.mu.Lock()
	g.model = norm
	g.mu.Unlock()
}

// Extract sends the prepared image and prompt to Gemini and parses the structured RawExtraction JSON.
// If the configured model returns HTTP 404 Not Found on Google AI Studio, Extract automatically
// falls back through standard Gemini Vision models (e.g. gemini-2.0-flash, gemini-1.5-flash, gemini-1.5-pro).
func (g *GeminiExtractor) Extract(ctx context.Context, image entities.PreparedImage, hints []string) (entities.RawExtraction, error) {
	reqBody, err := g.buildRequestBody(image, hints)
	if err != nil {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeInternal, "Không thể tạo request đọc giấy tờ", err)
	}

	// Quota của Google AI Studio là THEO TỪNG MODEL: xoay vòng sang model khác khi model
	// hiện tại bị 429/hết hạn mức thay vì chặn toàn bộ thí sinh.
	candidates := g.availableCandidates()
	if len(candidates) == 0 {
		msg := quotaExhaustedMessage
		if remaining := g.anyModelBlockedRemaining(); remaining > 0 && remaining <= 10*time.Minute {
			msg = fmt.Sprintf("Hệ thống tạm dừng gọi AI do vượt hạn mức. Vui lòng thử lại sau khoảng %d phút hoặc nhập thông tin thủ công.", int(remaining.Minutes())+1)
		}
		return entities.RawExtraction{}, NewPipelineError(ErrCodeQuotaExhausted, msg)
	}
	var lastErr *PipelineError
	var lastStatus int

	for _, candidateModel := range candidates {
		if stopErr := contextStopError(ctx); stopErr != nil {
			return entities.RawExtraction{}, stopErr
		}

		g.mu.RLock()
		baseURL := g.baseURL
		g.mu.RUnlock()

		endpoint := fmt.Sprintf("%s/%s:generateContent", baseURL, candidateModel)

		shouldTryNextModel := false
		for attempt := 0; attempt <= g.maxRetries; attempt++ {
			if stopErr := contextStopError(ctx); stopErr != nil {
				return entities.RawExtraction{}, stopErr
			}

			rawText, statusCode, callErr := g.doCall(ctx, candidateModel, endpoint, reqBody)
			if callErr == nil {
				g.setActiveModel(candidateModel)
				return ParseRawExtractionJSON(rawText)
			}

			if errors.Is(callErr, context.Canceled) {
				return entities.RawExtraction{}, context.Canceled
			}
			if stopErr := contextStopError(ctx); stopErr != nil {
				return entities.RawExtraction{}, stopErr
			}

			// If a model rejects system_instruction / response_mime_type with 400, try compatible Vision body once
			if statusCode == http.StatusBadRequest {
				if compatBody, compatErr := g.buildCompatibleRequestBody(image, hints); compatErr == nil {
					if compatText, compatStatus, compatCallErr := g.doCall(ctx, candidateModel, endpoint, compatBody); compatCallErr == nil {
						g.setActiveModel(candidateModel)
						return ParseRawExtractionJSON(compatText)
					} else {
						if errors.Is(compatCallErr, context.Canceled) {
							return entities.RawExtraction{}, context.Canceled
						}
						if stopErr := contextStopError(ctx); stopErr != nil {
							return entities.RawExtraction{}, stopErr
						}
						statusCode = compatStatus
						callErr = compatCallErr
					}
				}
			}

			lastStatus = statusCode
			var pErr *PipelineError
			if errors.As(callErr, &pErr) {
				if pErr.Code == ErrCodeExtractionBadOutput {
					return entities.RawExtraction{}, pErr
				}
				// Quota model hiện tại đã cạn -> xoay sang model kế tiếp (quota theo model).
				if pErr.Code == ErrCodeQuotaExhausted {
					log.Printf("[cccd.extractor] model=%s quota exhausted; rotating to next model", candidateModel)
					lastErr = pErr
					shouldTryNextModel = true
					break
				}
				// Timeout model: chỉ xoay sang model khác khi còn nhiều thời gian
				// (≥ 25s). Nếu không, trả timeout ngay để thí sinh không chờ vô ích.
				if pErr.Code == ErrCodeExtractionTimeout {
					if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) >= 25*time.Second {
						lastErr = pErr
						shouldTryNextModel = true
						break
					}
					return entities.RawExtraction{}, pErr
				}
				lastErr = pErr
			} else {
				lastErr = NewPipelineError(ErrCodeExtractionFailed, "Không kết nối được dịch vụ đọc giấy tờ", callErr)
			}

			// On HTTP 404 (model not found) or 400 (bad model body), advance to the next model.
			if statusCode == http.StatusNotFound || statusCode == http.StatusBadRequest {
				log.Printf("[cccd.extractor] model=%s returned status=%d; trying next fallback Gemini Vision model", candidateModel, statusCode)
				shouldTryNextModel = true
				break
			}

			// 429 rate limit / 5xx (503 UNAVAILABLE do model quá tải): xoay sang model khác.
			// Khoá model lỗi một thời gian ngắn để các request sau không đâm vào model đang chết.
			if statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError {
				if statusCode == http.StatusTooManyRequests {
					lastErr = NewPipelineError(ErrCodeQuotaExhausted, "Hệ thống tạm dừng gọi AI do vượt hạn mức tạm thời. Vui lòng thử lại sau ít phút.")
				} else {
					log.Printf("[cccd.extractor] model=%s unavailable status=%d; pausing model for %s and rotating", candidateModel, statusCode, g.quotaCooldown)
					g.blockModelFor(candidateModel, g.quotaCooldown)
					lastErr = NewPipelineError(ErrCodeExtractionFailed, "Các model đọc giấy tờ đang quá tải, vui lòng thử lại sau ít phút")
				}
				shouldTryNextModel = true
				break
			}
			if statusCode > 0 && !retryableHTTPStatuses[statusCode] {
				shouldTryNextModel = true
				break
			}

			if attempt < g.maxRetries {
				multiplier := time.Duration(1 << attempt)
				waitDur := 1 * time.Second * multiplier
				if lastStatus == http.StatusTooManyRequests {
					waitDur = 3 * time.Second * multiplier
				}
				select {
				case <-ctx.Done():
					return entities.RawExtraction{}, context.Canceled
				case <-time.After(waitDur):
				}
				continue
			}

			// Hết số lần retry trên model hiện tại mà vẫn lỗi (503/5xx/429) -> xoay model kế
			// thay vì trả lỗi ngay cho thí sinh.
			shouldTryNextModel = true
		}

		if !shouldTryNextModel {
			break
		}
	}

	if lastErr != nil {
		return entities.RawExtraction{}, lastErr
	}
	return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ đang lỗi hoặc quá tải")
}

// quotaExhaustedMessage is shown to candidates when Google reports quota exhaustion.
// (Không hứa "chờ X phút" vì quota ngày có thể tới hết ngày.)
const quotaExhaustedMessage = "Hệ thống đã dùng hết hạn mức đọc giấy tờ của AI. Vui lòng nhập thông tin thủ công hoặc thử lại sau khi hạn mức được làm mới."

// quotaResetLocation xấp xỉ giờ Thái Bình Dương (Google reset quota theo nửa đêm PT).
// Dùng fixed offset -8 để không phụ thuộc tzdata trong image Alpine.
var quotaResetLocation = time.FixedZone("PT", -8*3600)

// nextQuotaReset returns the next midnight Pacific time (when Google daily quota resets).
func nextQuotaReset(now time.Time) time.Time {
	pt := now.In(quotaResetLocation)
	next := time.Date(pt.Year(), pt.Month(), pt.Day()+1, 0, 0, 0, 0, quotaResetLocation)
	if d := time.Until(next); d > 24*time.Hour {
		return now.Add(24 * time.Hour)
	}
	return next
}

// blockModelFor pauses calls to a single model (quota is per model on Google AI Studio).
func (g *GeminiExtractor) blockModelFor(model string, d time.Duration) {
	if d <= 0 {
		d = g.quotaCooldown
	}
	g.mu.Lock()
	if g.quotaBlocks == nil {
		g.quotaBlocks = make(map[string]time.Time)
	}
	g.quotaBlocks[model] = time.Now().Add(d)
	g.mu.Unlock()
}

// modelBlockedRemaining reports how long a model is still paused (0 = available).
func (g *GeminiExtractor) modelBlockedRemaining(model string) time.Duration {
	g.mu.RLock()
	defer g.mu.RUnlock()
	until, ok := g.quotaBlocks[model]
	if !ok || !time.Now().Before(until) {
		return 0
	}
	return time.Until(until)
}

// availableCandidates returns the model rotation order, skipping models currently in cooldown.
func (g *GeminiExtractor) availableCandidates() []string {
	all := g.getCandidateModels()
	out := make([]string, 0, len(all))
	for _, m := range all {
		if g.modelBlockedRemaining(m) > 0 {
			continue
		}
		out = append(out, m)
	}
	return out
}

// anyModelBlockedRemaining returns the longest remaining pause across candidates (for messaging).
func (g *GeminiExtractor) anyModelBlockedRemaining() time.Duration {
	var max time.Duration
	for _, m := range g.getCandidateModels() {
		if d := g.modelBlockedRemaining(m); d > max {
			max = d
		}
	}
	return max
}

// geminiQuotaErrorBody parses a 429 body to decide whether the quota is hard-exhausted
// (daily/free-tier: retrying is pointless) and whether Google asked us to wait.
func geminiQuotaErrorBody(body []byte) (quotaKind string, retryDelay time.Duration) {
	// quotaKind: "daily" (PerDay -> chờ tới nửa đêm PT), "minute" (rate limit ngắn), "unknown".
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Details []struct {
				Type       string `json:"@type"`
				QuotaID    string `json:"quotaId"`
				RetryDelay string `json:"retryDelay"`
				Violations []struct {
					QuotaID     string `json:"quotaId"`
					QuotaMetric string `json:"quotaMetric"`
				} `json:"violations"`
			} `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		msg := strings.ToLower(envelope.Error.Message)
		if strings.Contains(msg, "quota") && (strings.Contains(msg, "exceed") || strings.Contains(msg, "exhaust")) {
			quotaKind = "unknown"
		}
		for _, d := range envelope.Error.Details {
			quotaIDs := []string{strings.ToLower(d.QuotaID)}
			for _, v := range d.Violations {
				quotaIDs = append(quotaIDs, strings.ToLower(v.QuotaID), strings.ToLower(v.QuotaMetric))
			}
			for _, quotaID := range quotaIDs {
				if strings.Contains(quotaID, "perday") || strings.Contains(quotaID, "per_day") {
					quotaKind = "daily"
				} else if strings.Contains(quotaID, "perminute") || strings.Contains(quotaID, "per_minute") {
					if quotaKind != "daily" {
						quotaKind = "minute"
					}
				}
			}
			if d.RetryDelay != "" {
				if parsed, err := time.ParseDuration(d.RetryDelay); err == nil {
					retryDelay = parsed
				}
			}
		}
	}
	if len(body) > 0 {
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "perday") || strings.Contains(lower, "per day") {
			quotaKind = "daily"
		}
	}
	return quotaKind, retryDelay
}

// contextStopError maps a done context to a coded pipeline error:
//   - client aborted          -> context.Canceled (worker ignores silently)
//   - deadline/timeout        -> ErrCodeExtractionTimeout with a retryable, user-facing message
func contextStopError(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return NewPipelineError(ErrCodeExtractionTimeout, "Dịch vụ đọc giấy tờ phản hồi quá lâu, vui lòng thử lại sau ít phút", err)
	}
	return context.Canceled
}

func (g *GeminiExtractor) doCall(ctx context.Context, modelName string, endpoint string, bodyBytes []byte) (string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", g.apiKey)

	resp, err := g.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || (ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled)) {
			log.Printf("[cccd.extractor] gemini request canceled by context (model=%s)", modelName)
			return "", 0, context.Canceled
		}
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			log.Printf("[cccd.extractor] gemini timeout (model=%s): %v", modelName, err)
			return "", 0, NewPipelineError(ErrCodeExtractionTimeout, "Không kết nối được dịch vụ đọc giấy tờ", err)
		}
		log.Printf("[cccd.extractor] gemini network error (model=%s): %v", modelName, err)
		return "", 0, NewPipelineError(ErrCodeExtractionFailed, "Không kết nối được dịch vụ đọc giấy tờ", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode != http.StatusOK {
		errSnippet := strings.TrimSpace(string(respBytes))
		if len(errSnippet) > 300 {
			errSnippet = errSnippet[:300]
		}
		log.Printf("[cccd.extractor] gemini api error model=%s status=%d detail=%s", modelName, resp.StatusCode, errSnippet)

		// 429: quota/rate limit. Hết quota ngày (hard) -> bật cooldown + fail fast;
		// rate limit tạm thời -> để vòng retry xử lý (có thể tôn trọng retryDelay).
		if resp.StatusCode == http.StatusTooManyRequests {
			quotaKind, retryDelay := geminiQuotaErrorBody(respBytes)
			switch quotaKind {
			case "daily":
				// Hạn mức NGÀY của riêng model này: khoá tới nửa đêm PT (Google reset) và
				// để Extract xoay sang model khác (quota Google tính theo từng model).
				until := nextQuotaReset(time.Now())
				g.blockModelFor(modelName, time.Until(until))
				log.Printf("[cccd.extractor] model=%s daily quota exhausted; blocked until %s (rotating to next model)", modelName, until.Format(time.RFC3339))
				return "", resp.StatusCode, NewPipelineError(ErrCodeQuotaExhausted, quotaExhaustedMessage)
			case "minute":
				// Rate limit tạm thời của model: khoá ngắn rồi xoay model khác ngay.
				wait := g.quotaCooldown
				if retryDelay > 0 && retryDelay < wait {
					wait = retryDelay
				}
				g.blockModelFor(modelName, wait)
				log.Printf("[cccd.extractor] model=%s rate limited (per-minute); blocked %s (rotating to next model)", modelName, wait)
				return "", resp.StatusCode, NewPipelineError(ErrCodeQuotaExhausted,
					fmt.Sprintf("Hệ thống tạm dừng gọi AI do vượt hạn mức tạm thời. Vui lòng thử lại sau khoảng %d giây.", int(wait.Seconds())))
			default:
				g.blockModelFor(modelName, g.quotaCooldown)
				return "", resp.StatusCode, NewPipelineError(ErrCodeQuotaExhausted, quotaExhaustedMessage)
			}
		}
		return "", resp.StatusCode, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ đang lỗi hoặc quá tải")
	}

	var envelope struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(respBytes, &envelope); err != nil {
		return "", resp.StatusCode, NewPipelineError(ErrCodeExtractionBadOutput, "Kết quả đọc giấy tờ sai cấu trúc", err)
	}
	if len(envelope.Candidates) == 0 || len(envelope.Candidates[0].Content.Parts) == 0 {
		return "", resp.StatusCode, NewPipelineError(ErrCodeExtractionBadOutput, "Dịch vụ đọc giấy tờ trả về rỗng")
	}
	selectedText := ""
	for _, part := range envelope.Candidates[0].Content.Parts {
		if !part.Thought && strings.TrimSpace(part.Text) != "" {
			selectedText = part.Text
		}
	}
	if selectedText == "" {
		selectedText = envelope.Candidates[0].Content.Parts[0].Text
	}
	return selectedText, http.StatusOK, nil
}

func rawExtractionResponseSchema() map[string]any {
	nullableStr := map[string]any{"type": "STRING", "nullable": true}
	return map[string]any{
		"type": "OBJECT",
		"properties": map[string]any{
			"is_id_card":          map[string]any{"type": "BOOLEAN"},
			"all_corners_visible": map[string]any{"type": "BOOLEAN"},
			"is_screen_photo":     map[string]any{"type": "BOOLEAN"},
			"is_photocopy":        map[string]any{"type": "BOOLEAN"},
			"is_blurry_or_glare":  map[string]any{"type": "BOOLEAN"},
			"card_title":          nullableStr,
			"side":                nullableStr,
			"id":                  nullableStr,
			"id_number":           nullableStr,
			"name":                nullableStr,
			"full_name":           nullableStr,
			"dob":                 nullableStr,
			"sex":                 nullableStr,
			"gender":              nullableStr,
			"nationality":         nullableStr,
			"home":                nullableStr,
			"address":             nullableStr,
			"address_province":    nullableStr,
			"address_district":    nullableStr,
			"address_ward":        nullableStr,
			"address_detail":      nullableStr,
			"address_entities": map[string]any{
				"type":     "OBJECT",
				"nullable": true,
				"properties": map[string]any{
					"province": nullableStr,
					"district": nullableStr,
					"ward":     nullableStr,
					"street":   nullableStr,
				},
			},
			"doe":        nullableStr,
			"ethnicity":  nullableStr,
			"religion":   nullableStr,
			"features":   nullableStr,
			"issue_date": nullableStr,
			"issue_loc":  nullableStr,
			"uncertain_fields": map[string]any{
				"type":  "ARRAY",
				"items": map[string]any{"type": "STRING"},
			},
		},
		"required": []string{
			"is_id_card",
			"all_corners_visible",
			"is_screen_photo",
			"is_photocopy",
			"is_blurry_or_glare",
			"id_number",
			"full_name",
			"dob",
			"gender",
			"ethnicity",
			"religion",
			"address_province",
			"address_district",
			"address_ward",
			"address_detail",
			"uncertain_fields",
		},
	}
}

func (g *GeminiExtractor) buildRequestBody(image entities.PreparedImage, hints []string) ([]byte, error) {
	b64 := base64.StdEncoding.EncodeToString(image.Data)
	mimeType := NormalizeImageMimeType(image.Mime)
	payload := map[string]any{
		"system_instruction": map[string]any{
			"parts": []map[string]any{
				{"text": SystemPrompt},
			},
		},
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{
						"inline_data": map[string]any{
							"mime_type": mimeType,
							"data":      b64,
						},
					},
					{
						"text": BuildUserPrompt(hints),
					},
				},
			},
		},
		"generation_config": map[string]any{
			"temperature":        0.0,
			"response_mime_type": "application/json",
			"response_schema":    rawExtractionResponseSchema(),
		},
	}
	return json.Marshal(payload)
}

// buildCompatibleRequestBody builds a universally compatible Gemini Vision generateContent request
// without top-level system_instruction in case an older endpoint rejects system_instruction.
func (g *GeminiExtractor) buildCompatibleRequestBody(image entities.PreparedImage, hints []string) ([]byte, error) {
	b64 := base64.StdEncoding.EncodeToString(image.Data)
	mimeType := NormalizeImageMimeType(image.Mime)
	combinedPrompt := SystemPrompt + "\n\n" + BuildUserPrompt(hints)
	payload := map[string]any{
		"contents": []map[string]any{
			{
				"parts": []map[string]any{
					{
						"inline_data": map[string]any{
							"mime_type": mimeType,
							"data":      b64,
						},
					},
					{
						"text": combinedPrompt,
					},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature": 0.0,
		},
	}
	return json.Marshal(payload)
}

// cleanMarkdownJSON strips optional ```json ... ``` or ~~~json ... ~~~ fences returned by LLM responses.
func cleanMarkdownJSON(text string) string {
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
		if idx := strings.Index(trimmed, "\n"); idx != -1 {
			trimmed = trimmed[idx+1:]
		}
		trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "```")
		trimmed = strings.TrimSuffix(strings.TrimSpace(trimmed), "~~~")
		trimmed = strings.TrimSpace(trimmed)
	}
	if start := strings.Index(trimmed, "{"); start != -1 {
		if end := strings.LastIndex(trimmed, "}"); end > start {
			trimmed = trimmed[start : end+1]
		}
	}
	return trimmed
}

// ParseRawExtractionJSON parses and validates the raw JSON string from Gemini into RawExtraction,
// tolerantly filling missing booleans as false and missing slices as empty slices.
func ParseRawExtractionJSON(text string) (entities.RawExtraction, error) {
	trimmed := cleanMarkdownJSON(text)
	if trimmed == "" {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionBadOutput, "Dịch vụ đọc giấy tờ trả về rỗng")
	}
	var out entities.RawExtraction
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return entities.RawExtraction{}, NewPipelineError(ErrCodeExtractionBadOutput, "Kết quả đọc giấy tờ sai cấu trúc", err)
	}
	if out.ID == nil && out.IDNumber != nil {
		out.ID = out.IDNumber
	} else if out.IDNumber == nil && out.ID != nil {
		out.IDNumber = out.ID
	}
	if out.Name == nil && out.FullName != nil {
		out.Name = out.FullName
	} else if out.FullName == nil && out.Name != nil {
		out.FullName = out.Name
	}
	if out.Sex == nil && out.Gender != nil {
		out.Sex = out.Gender
	} else if out.Gender == nil && out.Sex != nil {
		out.Gender = out.Sex
	}
	if out.AddressEntities.Province == nil && out.AddressProvince != nil {
		out.AddressEntities.Province = out.AddressProvince
	} else if out.AddressProvince == nil && out.AddressEntities.Province != nil {
		out.AddressProvince = out.AddressEntities.Province
	}
	if out.AddressEntities.District == nil && out.AddressDistrict != nil {
		out.AddressEntities.District = out.AddressDistrict
	} else if out.AddressDistrict == nil && out.AddressEntities.District != nil {
		out.AddressDistrict = out.AddressEntities.District
	}
	if out.AddressEntities.Ward == nil && out.AddressWard != nil {
		out.AddressEntities.Ward = out.AddressWard
	} else if out.AddressWard == nil && out.AddressEntities.Ward != nil {
		out.AddressWard = out.AddressEntities.Ward
	}
	if out.AddressEntities.Street == nil && out.AddressDetail != nil {
		out.AddressEntities.Street = out.AddressDetail
	} else if out.AddressDetail == nil && out.AddressEntities.Street != nil {
		out.AddressDetail = out.AddressEntities.Street
	}
	if out.UncertainFields == nil {
		out.UncertainFields = []string{}
	}
	return out, nil
}
