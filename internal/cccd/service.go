package cccd

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hskvinh/backend/internal/cccd/dto/response"
	"github.com/hskvinh/backend/internal/cccd/entities"
	"github.com/hskvinh/backend/internal/cccd/enum"
	"github.com/hskvinh/backend/internal/ws"
)

const (
	defaultJobTTL     = 3 * time.Minute // Strict max 3-minute TTL for ephemeral OCR results (Decree 13/2023)
	defaultCacheTTL   = 3 * time.Minute // Strict max 3-minute TTL for in-memory deduplication cache
	janitorTickPeriod = 60 * time.Second
)

type cachedBuildResult struct {
	result    *entities.BuildResult
	err       error
	expiresAt time.Time
}

type dhashCacheEntry struct {
	dHash     uint64
	result    *entities.BuildResult
	err       error
	expiresAt time.Time
}

// ExtractOptions carries optional request-scoped cache and identity hints for CCCD extraction.
type ExtractOptions struct {
	AccountID       int64
	SourceImageHash string
	ForceRescan     bool
}

type inflightExtraction struct {
	done    chan struct{}
	result  *entities.BuildResult
	err     error
	logOnce sync.Once
}

type asyncTask struct {
	userID     int64
	requestID  string
	imageBytes []byte
	opts       ExtractOptions
}

type activeJobCancel struct {
	userID int64
	cancel context.CancelFunc
}

// ComputeCacheKey computes a versioned SHA-256 cache key over the raw image bytes,
// the active Gemini model name, the prompt version hash, and the second-pass flag:
// cache_key = sha256(image_bytes + model_name + prompt_version_hash + second_pass_flag).
func ComputeCacheKey(imageBytes []byte, modelName string, promptVersionHash string, secondPassFlag bool) string {
	h := sha256.New()
	h.Write(imageBytes)
	h.Write([]byte("|model=" + NormalizeGeminiModelName(modelName)))
	if promptVersionHash == "" {
		promptVersionHash = PromptVersionHash()
	}
	h.Write([]byte("|prompt=" + promptVersionHash))
	if secondPassFlag {
		h.Write([]byte("|second_pass=true"))
	} else {
		h.Write([]byte("|second_pass=false"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ComputeSourceCacheKey computes a versioned SHA-256 key over the uncropped source image hash,
// the owning account ID, the active Gemini model name, and the prompt version hash:
// source_key = sha256(source_image_hash + account_id + model + prompt_ver).
func ComputeSourceCacheKey(sourceImageHash string, accountID int64, modelName string, promptVersionHash string) string {
	if sourceImageHash == "" {
		return ""
	}
	h := sha256.New()
	h.Write([]byte("src=" + sourceImageHash))
	h.Write([]byte(fmt.Sprintf("|acc=%d", accountID)))
	h.Write([]byte("|model=" + NormalizeGeminiModelName(modelName)))
	if promptVersionHash == "" {
		promptVersionHash = PromptVersionHash()
	}
	h.Write([]byte("|prompt=" + promptVersionHash))
	return hex.EncodeToString(h.Sum(nil))
}

// Service orchestrates image preprocessing, 2-pass Gemini extraction, cross-validation,
// and asynchronous worker execution with real-time WebSocket push notifications.
type Service struct {
	extractor         IdCardExtractor
	cfg               Config
	promptVersionHash string
	todayFn           func() time.Time
	sem               chan struct{}
	hub               *ws.Hub

	jobQueue chan asyncTask
	jobsMu   sync.RWMutex
	jobs     map[string]*entities.AsyncJobRecord

	cancelsMu     sync.Mutex
	activeCancels map[string]activeJobCancel

	dedupMu        sync.Mutex
	cache          map[string]cachedBuildResult
	dhashByAccount map[int64][]dhashCacheEntry
	inflight       map[string]*inflightExtraction
	// inflightJobs maps croppedKey -> requestID so repeated uploads of the SAME image while
	// a job is still running reuse that job instead of queueing a duplicate (and polling twice).
	inflightJobs map[string]string
}

// NewService constructs an IdCardService with a concurrency semaphore and async job queue.
func NewService(extractor IdCardExtractor, cfg Config, todayFn func() time.Time) *Service {
	if cfg.MaxConcurrency <= 0 {
		cfg.MaxConcurrency = 4
	}
	if todayFn == nil {
		todayFn = func() time.Time {
			now := time.Now().UTC()
			return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		}
	}
	return &Service{
		extractor:         extractor,
		cfg:               cfg,
		promptVersionHash: PromptVersionHash(),
		todayFn:           todayFn,
		sem:               make(chan struct{}, cfg.MaxConcurrency),
		jobQueue:          make(chan asyncTask, 128),
		jobs:              make(map[string]*entities.AsyncJobRecord),
		activeCancels:     make(map[string]activeJobCancel),
		cache:             make(map[string]cachedBuildResult),
		dhashByAccount:    make(map[int64][]dhashCacheEntry),
		inflight:          make(map[string]*inflightExtraction),
		inflightJobs:      make(map[string]string),
	}
}

// SetPromptVersionHash overrides the active prompt version hash used for cache key computation.
func (s *Service) SetPromptVersionHash(hash string) {
	s.dedupMu.Lock()
	s.promptVersionHash = hash
	s.dedupMu.Unlock()
}

// Config returns the service's active configuration.
func (s *Service) Config() Config {
	return s.cfg
}

// SetHub attaches the WebSocket Hub so completed async extraction jobs are pushed to the user in real time,
// and registers a disconnect hook to cancel in-flight OCR tasks when the user disconnects.
func (s *Service) SetHub(hub *ws.Hub) {
	s.hub = hub
	if hub != nil {
		hub.AddOnUserDisconnected(s.CancelUserTasks)
	}
}

// StartWorkers launches background goroutine workers and the 60s background janitor ticker.
func (s *Service) StartWorkers(ctx context.Context) {
	workerCount := s.cfg.MaxConcurrency
	if workerCount <= 0 {
		workerCount = 2
	}
	for i := 0; i < workerCount; i++ {
		go s.workerLoop(ctx)
	}
	go s.janitorLoop(ctx)
}

func (s *Service) janitorLoop(ctx context.Context) {
	ticker := time.NewTicker(janitorTickPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.evictExpired(now.UTC())
		}
	}
}

func (s *Service) evictExpired(now time.Time) {
	s.jobsMu.Lock()
	for id, rec := range s.jobs {
		if now.Sub(rec.CreatedAt) > defaultJobTTL {
			delete(s.jobs, id)
		}
	}
	s.jobsMu.Unlock()

	s.dedupMu.Lock()
	for k, entry := range s.cache {
		if now.After(entry.expiresAt) {
			delete(s.cache, k)
		}
	}
	for accID, entries := range s.dhashByAccount {
		kept := entries[:0]
		for _, e := range entries {
			if now.Before(e.expiresAt) {
				kept = append(kept, e)
			}
		}
		if len(kept) == 0 {
			delete(s.dhashByAccount, accID)
		} else {
			s.dhashByAccount[accID] = kept
		}
	}
	s.dedupMu.Unlock()
}

// CancelUserTasks cancels all in-flight asynchronous OCR tasks belonging to a positive userID.
func (s *Service) CancelUserTasks(userID int64) {
	if userID <= 0 {
		return
	}
	s.cancelsMu.Lock()
	cancels := make([]context.CancelFunc, 0, len(s.activeCancels))
	for reqID, entry := range s.activeCancels {
		if entry.userID == userID {
			if entry.cancel != nil {
				cancels = append(cancels, entry.cancel)
			}
			delete(s.activeCancels, reqID)
		}
	}
	s.cancelsMu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

func (s *Service) workerLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case task := <-s.jobQueue:
			timeoutSec := int(s.cfg.GeminiTimeoutSec*2) + 20
			if timeoutSec < 60 {
				timeoutSec = 60
			}
			jobCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)

			s.cancelsMu.Lock()
			s.activeCancels[task.requestID] = activeJobCancel{
				userID: task.userID,
				cancel: cancel,
			}
			s.cancelsMu.Unlock()

			started := time.Now()
			opts := task.opts
			if opts.AccountID == 0 {
				opts.AccountID = task.userID
			}
			result, err := s.safeRunWithOptions(jobCtx, task.imageBytes, opts)
			elapsed := time.Since(started).Milliseconds()
			cancel()

			// Zero out in-memory image slice immediately after processing
			for i := range task.imageBytes {
				task.imageBytes[i] = 0
			}
			task.imageBytes = nil

			s.cancelsMu.Lock()
			delete(s.activeCancels, task.requestID)
			s.cancelsMu.Unlock()

			now := time.Now().UTC()
			var wsPayload *response.IdCardResponseDTO

			s.jobsMu.Lock()
			if rec, ok := s.jobs[task.requestID]; ok && rec.UserID == task.userID {
				rec.UpdatedAt = now
				rec.CompletedAt = &now
				rec.ElapsedMs = elapsed
				if err != nil {
					rec.Status = enum.JobStatusFailed
					var pErr *PipelineError
					if errors.As(err, &pErr) {
						rec.ErrorCode = int(pErr.Code)
						msg := pErr.Message
						rec.Error = &msg
						wsPayload = ToErrorIdCardResponseDTO(pErr.Code, pErr.Message, task.requestID, elapsed)
					} else {
						rec.ErrorCode = int(ErrCodeInternal)
						msg := "Lỗi hệ thống"
						rec.Error = &msg
						wsPayload = ToErrorIdCardResponseDTO(ErrCodeInternal, "Lỗi hệ thống", task.requestID, elapsed)
					}
				} else {
					rec.Status = enum.JobStatusCompleted
					rec.Result = result
					rec.ErrorCode = int(ErrCodeOK)
					wsPayload = ToIdCardResponseDTO(result, task.requestID, elapsed)
				}
			}
			s.jobsMu.Unlock()

			s.releaseInflightJob(task.requestID)

			if s.hub != nil && task.userID > 0 && wsPayload != nil {
				s.hub.SendToUser(task.userID, ws.EventCCCDExtracted, wsPayload)
			}
		}
	}
}

// EnqueueAsync performs fast pre-validation, registers an AsyncJobRecord, and pushes the task
// to the background worker queue so the HTTP handler can immediately return 202 Accepted.
func (s *Service) EnqueueAsync(userID int64, imageBytes []byte, requestID string) (*entities.AsyncJobRecord, error) {
	return s.EnqueueAsyncWithOptions(userID, imageBytes, requestID, ExtractOptions{AccountID: userID})
}

// EnqueueAsyncWithOptions performs fast pre-validation, checks the O(1) dual-key cache first
// (skipping preprocessing & Gemini on hit), and otherwise enqueues to the background worker pool.
func (s *Service) EnqueueAsyncWithOptions(userID int64, imageBytes []byte, requestID string, opts ExtractOptions) (*entities.AsyncJobRecord, error) {
	if len(imageBytes) == 0 {
		return nil, NewPipelineError(ErrCodeInvalidParams, "Thiếu file ảnh trong request")
	}
	if s.cfg.MaxUploadBytes > 0 && len(imageBytes) > s.cfg.MaxUploadBytes {
		mb := float64(s.cfg.MaxUploadBytes) / (1024.0 * 1024.0)
		return nil, NewPipelineError(ErrCodeFileTooLarge, fmt.Sprintf("Ảnh vượt quá %g MB", mb))
	}
	if _, _, err := ValidateImageMagicBytes(imageBytes); err != nil {
		return nil, err
	}
	if opts.AccountID == 0 {
		opts.AccountID = userID
	}

	started := time.Now()
	now := started.UTC()
	s.jobsMu.Lock()
	if requestID == "" {
		requestID = generateRequestID()
	} else if _, exists := s.jobs[requestID]; exists {
		// Prevent cross-user job hijack via duplicate/colliding X-Request-ID
		requestID = generateRequestID()
	}
	rec := &entities.AsyncJobRecord{
		RequestID: requestID,
		UserID:    userID,
		Status:    enum.JobStatusProcessing,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.jobs[requestID] = rec
	s.jobsMu.Unlock()

	// Fast-path O(1) Dual-Key cache hit: skip preprocessing, queue, and AI completely (< 15ms).
	// Also serves negative-cached expired CMND rejections (errorCode=24) with 0 AI tokens spent.
	if !opts.ForceRescan {
		if cached, cachedErr, hitLabel := s.lookupDualKeyCache(imageBytes, opts, time.Now()); cached != nil || cachedErr != nil {
			elapsed := time.Since(started).Milliseconds()
			completedAt := time.Now().UTC()
			if cachedErr != nil {
				code := ErrCodeDocumentExpired
				msg := MsgDocumentExpired
				var pErr *PipelineError
				if errors.As(cachedErr, &pErr) {
					code = pErr.Code
					msg = pErr.Message
				}
				s.jobsMu.Lock()
				rec.Status = enum.JobStatusFailed
				rec.ErrorCode = int(code)
				msgCopy := msg
				rec.Error = &msgCopy
				rec.ElapsedMs = elapsed
				rec.UpdatedAt = completedAt
				rec.CompletedAt = &completedAt
				copyRec := *rec
				s.jobsMu.Unlock()

				log.Printf("[cccd.pipeline] async fast-path negative cache hit (%s, code=%d) rid=%s elapsed_ms=%d", hitLabel, code, requestID, elapsed)
				if s.hub != nil && userID > 0 {
					wsPayload := ToErrorIdCardResponseDTO(code, msg, requestID, elapsed)
					s.hub.SendToUser(userID, ws.EventCCCDExtracted, wsPayload)
				}
				return &copyRec, nil
			}
			s.jobsMu.Lock()
			rec.Status = enum.JobStatusCompleted
			rec.Result = cached
			rec.ErrorCode = int(ErrCodeOK)
			rec.ElapsedMs = elapsed
			rec.UpdatedAt = completedAt
			rec.CompletedAt = &completedAt
			copyRec := *rec
			s.jobsMu.Unlock()

			log.Printf("[cccd.pipeline] async fast-path cache hit (%s) rid=%s elapsed_ms=%d", hitLabel, requestID, elapsed)
			if s.hub != nil && userID > 0 {
				wsPayload := ToIdCardResponseDTO(cached, requestID, elapsed)
				s.hub.SendToUser(userID, ws.EventCCCDExtracted, wsPayload)
			}
			return &copyRec, nil
		}
	}

	// Reuse an in-flight job for the exact same image instead of queueing a duplicate.
	// (The FE may issue the same upload twice — e.g. crop-confirm + auto-scan — previously
	// this created two jobs, duplicated polling, and flooded "joining in-flight" logs.)
	croppedKey := ComputeCacheKey(imageBytes, s.activeModelName(), s.promptVersionHash, s.cfg.SecondPassOnConflict)
	if !opts.ForceRescan {
		s.dedupMu.Lock()
		if existingID, ok := s.inflightJobs[croppedKey]; ok {
			s.dedupMu.Unlock()
			s.jobsMu.Lock()
			existing, exists := s.jobs[existingID]
			if exists && existing.UserID == userID &&
				existing.Status != enum.JobStatusCompleted && existing.Status != enum.JobStatusFailed {
				copyRec := *existing
				s.jobsMu.Unlock()
				// Job của chính request này (hiếm) hoặc job trùng ảnh: trả lại để FE subscribe.
				if existingID != requestID {
					s.jobsMu.Lock()
					delete(s.jobs, requestID)
					s.jobsMu.Unlock()
					log.Printf("[cccd.pipeline] reuse in-flight job (sha256=%s) rid=%s (deduped upload)", croppedKey[:12], existingID)
				}
				return &copyRec, nil
			}
			s.jobsMu.Unlock()
			// Job cũ đã xong/bị xoá: ghi đè bằng job mới bên dưới.
		} else {
			s.dedupMu.Unlock()
		}
		s.dedupMu.Lock()
		s.inflightJobs[croppedKey] = requestID
		s.dedupMu.Unlock()
	}

	imgCopy := append([]byte(nil), imageBytes...)
	select {
	case s.jobQueue <- asyncTask{
		userID:     userID,
		requestID:  requestID,
		imageBytes: imgCopy,
		opts:       opts,
	}:
		return rec, nil
	default:
		s.jobsMu.Lock()
		delete(s.jobs, requestID)
		s.jobsMu.Unlock()
		return nil, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ đang lỗi hoặc quá tải")
	}
}

// releaseInflightJob removes any croppedKey -> requestID mapping once a job finishes so the
// next upload of the same image runs a fresh extraction.
func (s *Service) releaseInflightJob(requestID string) {
	if requestID == "" {
		return
	}
	s.dedupMu.Lock()
	for key, id := range s.inflightJobs {
		if id == requestID {
			delete(s.inflightJobs, key)
		}
	}
	s.dedupMu.Unlock()
}

// GetJob retrieves an AsyncJobRecord by requestID, strictly enforcing positive user ownership,
// O(1) lazy expiration (max 3-minute TTL), and single-read auto-purge for completed/failed jobs.
func (s *Service) GetJob(requestID string, userID int64) (*entities.AsyncJobRecord, bool) {
	now := time.Now().UTC()
	s.jobsMu.Lock()
	defer s.jobsMu.Unlock()

	rec, exists := s.jobs[requestID]
	if !exists {
		return nil, false
	}
	if now.Sub(rec.CreatedAt) > defaultJobTTL {
		delete(s.jobs, requestID)
		return nil, false
	}
	if userID <= 0 || rec.UserID <= 0 || rec.UserID != userID {
		return nil, false
	}
	copyRec := *rec
	if rec.Status == enum.JobStatusCompleted || rec.Status == enum.JobStatusFailed {
		delete(s.jobs, requestID)
	}
	return &copyRec, true
}

// Process executes the full ID card extraction and cross-validation pipeline synchronously.
// Never logs PII (ID numbers, names, birth dates, or addresses).
func (s *Service) Process(ctx context.Context, imageBytes []byte, requestID string) *response.IdCardResponseDTO {
	return s.ProcessWithOptions(ctx, imageBytes, requestID, ExtractOptions{})
}

// ProcessWithOptions executes synchronous extraction honoring X-Source-Image-Hash and X-Force-Rescan.
func (s *Service) ProcessWithOptions(ctx context.Context, imageBytes []byte, requestID string, opts ExtractOptions) *response.IdCardResponseDTO {
	if requestID == "" {
		requestID = generateRequestID()
	}
	started := time.Now()

	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		elapsed := time.Since(started).Milliseconds()
		return ToErrorIdCardResponseDTO(ErrCodeExtractionTimeout, "Không kết nối được dịch vụ đọc giấy tờ", requestID, elapsed)
	}
	defer func() { <-s.sem }()

	result, err := s.safeRunWithOptions(ctx, imageBytes, opts)
	elapsed := time.Since(started).Milliseconds()

	if err != nil {
		var pErr *PipelineError
		if errors.As(err, &pErr) {
			log.Printf("[cccd.pipeline] rid=%s error code=%d elapsed_ms=%d", requestID, pErr.Code, elapsed)
			return ToErrorIdCardResponseDTO(pErr.Code, pErr.Message, requestID, elapsed)
		}
		// Context hết hạn / bị hủy trong lúc gọi Gemini không phải "lỗi hệ thống" — trả mã
		// timeout (21) để FE hiển thị "thử lại sau ít phút" thay vì "Lỗi hệ thống".
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			log.Printf("[cccd.pipeline] rid=%s ai timeout elapsed_ms=%d", requestID, elapsed)
			return ToErrorIdCardResponseDTO(ErrCodeExtractionTimeout, "Dịch vụ đọc giấy tờ phản hồi quá lâu, vui lòng thử lại sau ít phút", requestID, elapsed)
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			log.Printf("[cccd.pipeline] rid=%s canceled elapsed_ms=%d", requestID, elapsed)
			return ToErrorIdCardResponseDTO(ErrCodeExtractionTimeout, "Yêu cầu đọc giấy tờ đã bị hủy, vui lòng thử lại", requestID, elapsed)
		}
		log.Printf("[cccd.pipeline] rid=%s unexpected error elapsed_ms=%d", requestID, elapsed)
		return ToErrorIdCardResponseDTO(ErrCodeInternal, "Lỗi hệ thống", requestID, elapsed)
	}

	log.Printf("[cccd.pipeline] rid=%s ok decision=%s type=%s elapsed_ms=%d",
		requestID, result.Data.Decision, result.Data.TypeNew, elapsed)

	return ToIdCardResponseDTO(result, requestID, elapsed)
}

func (s *Service) activeModelName() string {
	if mn, ok := s.extractor.(ModelNamedExtractor); ok {
		if m := mn.ModelName(); m != "" {
			return m
		}
	}
	return NormalizeGeminiModelName(s.cfg.GeminiModel)
}

func (s *Service) safeRunWithOptions(ctx context.Context, imageBytes []byte, opts ExtractOptions) (res *entities.BuildResult, err error) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[cccd.pipeline] recovered panic during extraction: %v", r)
			res = nil
			err = NewPipelineError(ErrCodeInternal, "Lỗi hệ thống")
		}
	}()
	return s.runWithOptions(ctx, imageBytes, opts)
}

func (s *Service) lookupDualKeyCache(imageBytes []byte, opts ExtractOptions, now time.Time) (*entities.BuildResult, error, string) {
	modelName := s.activeModelName()
	s.dedupMu.Lock()
	defer s.dedupMu.Unlock()

	croppedKey := ComputeCacheKey(imageBytes, modelName, s.promptVersionHash, s.cfg.SecondPassOnConflict)
	if cached, ok := s.cache[croppedKey]; ok {
		if now.Before(cached.expiresAt) {
			return cached.result, cached.err, "cropped_sha256"
		}
		delete(s.cache, croppedKey)
	}

	if opts.SourceImageHash != "" {
		sourceKey := ComputeSourceCacheKey(opts.SourceImageHash, opts.AccountID, modelName, s.promptVersionHash)
		if cached, ok := s.cache[sourceKey]; ok {
			if now.Before(cached.expiresAt) {
				// Populate croppedKey too for subsequent exact-byte hits
				s.cache[croppedKey] = cached
				return cached.result, cached.err, "source_sha256"
			}
			delete(s.cache, sourceKey)
		}
	}
	return nil, nil, ""
}

func (s *Service) lookupDHashCache(accountID int64, dHash uint64, now time.Time) (*entities.BuildResult, error) {
	s.dedupMu.Lock()
	defer s.dedupMu.Unlock()

	entries := s.dhashByAccount[accountID]
	if len(entries) == 0 {
		return nil, nil
	}
	for _, entry := range entries {
		if now.After(entry.expiresAt) {
			continue
		}
		if HammingDistance64(dHash, entry.dHash) <= MaxDHashHammingDistance {
			return entry.result, entry.err
		}
	}
	return nil, nil
}

func (s *Service) runWithOptions(ctx context.Context, imageBytes []byte, opts ExtractOptions) (*entities.BuildResult, error) {
	if s.extractor == nil {
		return nil, NewPipelineError(ErrCodeExtractionFailed, "Dịch vụ đọc giấy tờ chưa được cấu hình")
	}

	now := time.Now()
	modelName := s.activeModelName()

	// 1. O(1) Dual-Key cache lookup BEFORE image preprocessing & AI API (unless ForceRescan)
	if !opts.ForceRescan {
		if cached, cachedErr, hitLabel := s.lookupDualKeyCache(imageBytes, opts, now); cached != nil || cachedErr != nil {
			if cachedErr != nil {
				log.Printf("[cccd.pipeline] negative cache hit (%s, code=%d) - skipped preprocessing and AI API", hitLabel, pipelineErrorCode(cachedErr))
				return nil, cachedErr
			}
			log.Printf("[cccd.pipeline] cache hit (%s) - skipped preprocessing and AI API", hitLabel)
			return cached, nil
		}
	}

	// 2. Decode & preprocess image (max edge 1280px)
	prepared, err := PrepareImage(imageBytes, s.cfg)
	if err != nil {
		return nil, err
	}

	// 3. Perceptual 64-bit dHash fallback (Hamming distance <= 4 within same account_id)
	dHash, hasDHash := ComputeDHashFromBytes(prepared.Data)
	if !opts.ForceRescan && hasDHash {
		if cached, cachedErr := s.lookupDHashCache(opts.AccountID, dHash, time.Now()); cached != nil || cachedErr != nil {
			if cachedErr != nil {
				log.Printf("[cccd.pipeline] perceptual dHash negative cache hit (hamming<=%d, code=%d) - saved AI API tokens", MaxDHashHammingDistance, pipelineErrorCode(cachedErr))
				return nil, cachedErr
			}
			log.Printf("[cccd.pipeline] perceptual dHash cache hit (hamming<=%d) - saved AI API tokens", MaxDHashHammingDistance)
			return cached, nil
		}
	}

	s.dedupMu.Lock()
	croppedKey := ComputeCacheKey(imageBytes, modelName, s.promptVersionHash, s.cfg.SecondPassOnConflict)
	sourceKey := ""
	if opts.SourceImageHash != "" {
		sourceKey = ComputeSourceCacheKey(opts.SourceImageHash, opts.AccountID, modelName, s.promptVersionHash)
	}

	if !opts.ForceRescan {
		if flight, ok := s.inflight[croppedKey]; ok {
			s.dedupMu.Unlock()
			// Chỉ log 1 lần cho mỗi lượt trích xuất để không làm ngập log docker.
			flight.logOnce.Do(func() {
				log.Printf("[cccd.pipeline] joining in-flight extraction (sha256=%s) - saved duplicate Gemini API call", croppedKey[:12])
			})
			select {
			case <-ctx.Done():
				return nil, NewPipelineError(ErrCodeExtractionTimeout, "Không kết nối được dịch vụ đọc giấy tờ", ctx.Err())
			case <-flight.done:
				return flight.result, flight.err
			}
		}
	}

	flight := &inflightExtraction{done: make(chan struct{})}
	if !opts.ForceRescan {
		s.inflight[croppedKey] = flight
	}
	s.dedupMu.Unlock()

	defer func() {
		s.dedupMu.Lock()
		if !opts.ForceRescan {
			delete(s.inflight, croppedKey)
		}
		shouldCacheSuccess := flight.err == nil && flight.result != nil
		shouldCacheExpired := isDocumentExpiredError(flight.err)
		if shouldCacheSuccess || shouldCacheExpired {
			expiresAt := time.Now().Add(defaultCacheTTL)
			var entry cachedBuildResult
			var dEntry dhashCacheEntry
			if shouldCacheSuccess {
				entry = cachedBuildResult{
					result:    flight.result,
					expiresAt: expiresAt,
				}
				dEntry = dhashCacheEntry{
					dHash:     dHash,
					result:    flight.result,
					expiresAt: expiresAt,
				}
			} else {
				// Negative cache for expired CMND (errorCode=24, zero PII): prevents spam re-uploads from burning AI tokens.
				entry = cachedBuildResult{
					result:    nil,
					err:       flight.err,
					expiresAt: expiresAt,
				}
				dEntry = dhashCacheEntry{
					dHash:     dHash,
					result:    nil,
					err:       flight.err,
					expiresAt: expiresAt,
				}
			}
			s.cache[croppedKey] = entry
			if sourceKey != "" {
				s.cache[sourceKey] = entry
			}
			if hasDHash {
				existing := s.dhashByAccount[opts.AccountID]
				existing = append(existing, dEntry)
				if len(existing) > 16 {
					existing = existing[len(existing)-16:]
				}
				s.dhashByAccount[opts.AccountID] = existing
			}
		}
		close(flight.done)
		s.dedupMu.Unlock()
	}()

	result, extractErr := s.extractAndBuild(ctx, prepared)

	// Tight-crop recovery: the frontend crop tool can leave the card corners flush with the
	// image border, which the vision model reports as "thiếu góc". Pre-cropped uploads
	// (identified by X-Source-Image-Hash) get exactly one retry with a neutral border so the
	// corners are visibly separated from the edge.
	if extractErr != nil && opts.SourceImageHash != "" && shouldRetryWithPadding(extractErr) {
		// Chỉ retry khi còn đủ thời gian cho một lượt gọi Gemini nữa; tránh biến một
		// ảnh lỗi thành lỗi timeout toàn cục (worker cap 60s).
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 20*time.Second {
			log.Printf("[cccd.pipeline] skip padded retry: only %s left", time.Until(deadline).Round(time.Second))
		} else if padded, ok := padPreparedImage(prepared, 0.035); ok {
			log.Printf("[cccd.pipeline] retrying pre-cropped image with neutral padding (code=%d)", pipelineErrorCode(extractErr))
			result, extractErr = s.extractAndBuild(ctx, padded)
		}
	}

	flight.result = result
	flight.err = extractErr
	return result, extractErr
}

// shouldRetryWithPadding reports whether a pre-cropped image failed because the card seems
// incomplete/undetected at the image border (the typical tight-crop failure mode).
func shouldRetryWithPadding(err error) bool {
	var pErr *PipelineError
	if !errors.As(err, &pErr) {
		return false
	}
	return pErr.Code == ErrCodeCardIncomplete || pErr.Code == ErrCodeCardNotFound
}

// pipelineErrorCode returns the numeric pipeline error code, or 0 for unknown errors.
func pipelineErrorCode(err error) int {
	var pErr *PipelineError
	if errors.As(err, &pErr) {
		return int(pErr.Code)
	}
	return 0
}

func (s *Service) extractAndBuild(ctx context.Context, prepared entities.PreparedImage) (*entities.BuildResult, error) {
	raw, err := s.extractor.Extract(ctx, prepared, nil)
	if err != nil {
		return nil, err
	}
	if err := guardRawExtraction(raw); err != nil {
		return nil, err
	}

	today := s.todayFn()
	result, err := BuildCard(raw, today, prepared.Warnings...)
	if err != nil {
		return nil, err
	}

	// Second pass when cross-field conflicts exist (e.g., CCCD digit vs sex or birth year)
	if s.cfg.SecondPassOnConflict && len(result.Conflicts) > 0 {
		hints := make([]string, 0, len(result.Conflicts))
		for k := range result.Conflicts {
			hints = append(hints, k)
		}
		sort.Strings(hints)

		raw2, err2 := s.extractor.Extract(ctx, prepared, hints)
		if err2 == nil {
			if gErr := guardRawExtraction(raw2); gErr == nil {
				if result2, bErr := BuildCard(raw2, today, prepared.Warnings...); bErr == nil {
					if result2.Penalty < result.Penalty {
						result = result2
					}
				}
			}
		} else {
			var pErr *PipelineError
			if errors.As(err2, &pErr) {
				log.Printf("[cccd.pipeline] second pass skipped code=%d", pErr.Code)
			}
		}
	}

	return result, nil
}

func isDocumentExpiredError(err error) bool {
	var pErr *PipelineError
	return errors.As(err, &pErr) && pErr.Code == ErrCodeDocumentExpired
}

// isLegacyCMNDExtraction detects obvious deprecated Vietnam CMND cards directly from raw headers or 9-digit IDs
// before field normalization. Full card-type classification rejection (including cmnd_12_front & old_back)
// is also enforced in BuildCard right after DetectCard.
func isLegacyCMNDExtraction(raw entities.RawExtraction) bool {
	if raw.CardTitle != nil {
		title := strings.ToLower(StripAccents(*raw.CardTitle))
		if strings.Contains(title, "chung minh") {
			return true
		}
	}
	rawID := raw.ID
	if rawID == nil {
		rawID = raw.IDNumber
	}
	if rawID != nil {
		digits := extractDigitsOnly(*rawID)
		if len(digits) == 9 {
			return true
		}
	}
	return false
}

func extractDigitsOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func guardRawExtraction(raw entities.RawExtraction) error {
	if !raw.IsIDCard {
		return NewPipelineError(ErrCodeCardNotFound, "Không tìm thấy giấy tờ tùy thân trong ảnh")
	}
	if !raw.AllCornersVisible {
		return NewPipelineError(ErrCodeCardIncomplete, "Giấy tờ bị thiếu góc, vui lòng chụp đủ 4 góc")
	}
	if isLegacyCMNDExtraction(raw) {
		return NewPipelineError(ErrCodeDocumentExpired, MsgDocumentExpired)
	}
	return nil
}

func generateRequestID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
