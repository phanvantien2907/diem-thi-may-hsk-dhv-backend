package candidate

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hskvinh/backend/internal/candidate/dto/request"
	"github.com/hskvinh/backend/internal/candidate/enum"
	"github.com/hskvinh/backend/internal/exception"
	"github.com/hskvinh/backend/internal/middleware"
	"github.com/hskvinh/backend/internal/utils"
)

// Handler wires HTTP requests to the candidate Service.
type Handler struct {
	svc       *Service
	jwtSecret string
}

// NewHandler creates a candidate Handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// SetJWTSecret configures the JWT secret used to verify ephemeral Zero-Trust PII access tokens (`scope: "pii_access"`).
func (h *Handler) SetJWTSecret(secret string) { h.jwtSecret = secret }

// CreateProfile POST /me/candidate-profile
// @Summary Tạo hồ sơ thí sinh
// @Description Khởi tạo hồ sơ chi tiết cho thí sinh (sau khi đăng ký tài khoản).
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.CreateProfileRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me/candidate-profile [post]
func (h *Handler) CreateProfile(c *gin.Context) {
	var req request.CreateProfileRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	cand, err := h.svc.CreateProfile(c.Request.Context(), req, utils.MustAccountID(c))
	if err != nil {
		utils.Conflict(c, err.Error())
		return
	}
	utils.Created(c, cand)
}

// GetMyProfile GET /me/candidate-profile
// @Summary Lấy hồ sơ thí sinh
// @Description Xem hồ sơ chi tiết của bản thân.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 404 {object} map[string]interface{} "Không tìm thấy hồ sơ"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me/candidate-profile [get]
func (h *Handler) GetMyProfile(c *gin.Context) {
	cand, err := h.svc.GetMyProfile(c.Request.Context(), utils.MustAccountID(c))
	if err != nil {
		utils.NotFound(c, err.Error())
		return
	}
	utils.OK(c, cand)
}

// GetMyDocuments GET /me/candidate-profile/documents
// @Summary Lấy danh sách giấy tờ tùy thân
// @Description Xem danh sách giấy tờ tùy thân (CCCD/Passport) của bản thân.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 404 {object} map[string]interface{} "Không tìm thấy hồ sơ thí sinh"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me/candidate-profile/documents [get]
func (h *Handler) GetMyDocuments(c *gin.Context) {
	docs, err := h.svc.GetMyDocuments(c.Request.Context(), utils.MustAccountID(c))
	if err != nil {
		// Business error (no candidate profile) → 404
		if err.Error() == "chưa có hồ sơ thí sinh" {
			utils.NotFound(c, err.Error())
			return
		}
		// Infrastructure error → 500 with generic Vietnamese message
		utils.InternalServerError(c, "Không thể tải danh sách giấy tờ")
		return
	}
	dtos := ToDocumentResponseDTOList(docs)
	if len(docs) > 0 && docs[0].CandidateDocumentType == enum.DocumentTypeBirthCert {
		if g, gErr := h.svc.GetActiveGuardianByCandidateID(c.Request.Context(), docs[0].CandidateDocumentCandidateID); gErr == nil && g != nil {
			gDTO := ToGuardianResponseDTO(*g)
			dtos[0].Guardian = &gDTO
		}
	}
	utils.OK(c, dtos)
}

// PatchMyProfile PATCH /me/candidate-profile
func (h *Handler) PatchMyProfile(c *gin.Context) {
	var req request.PatchProfileRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	cand, err := h.svc.PatchMyProfile(c.Request.Context(), utils.MustAccountID(c), req)
	if err != nil {
		switch {
		case errors.Is(err, exception.ErrOptimisticLockConflict):
			utils.OptimisticLockConflict(c)
		case errors.Is(err, ErrActiveRegistration):
			utils.Conflict(c, err.Error())
		case err.Error() == exception.MsgInvalidVersion:
			utils.BadRequest(c, err.Error())
		default:
			utils.NotFound(c, err.Error())
		}
		return
	}
	utils.OK(c, cand)
}

// UploadDocument POST /me/candidate-profile/documents
// GetUploadSignature GET /candidates/upload-signature
// @Summary GetUploadSignature
// @Description Endpoint for GetUploadSignature
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Success"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Router /candidates/upload-signature [get]
func (h *Handler) GetUploadSignature(c *gin.Context) {
	sig, err := h.svc.GetUploadSignature(c.Request.Context())
	if err != nil {
		utils.InternalServerError(c, "Không thể tạo chữ ký tải lên")
		return
	}
	utils.OK(c, sig)
}

// UploadDocument POST /me/candidate-profile/documents
// @Summary Upload giấy tờ tùy thân
// @Description Lưu URL ảnh CCCD/Passport đã upload lên Cloudinary. Ảnh chân dung được kiểm tra tự động; nếu không hợp lệ, yêu cầu bị chặn với HTTP 400 và không lưu hồ sơ.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body request.UploadDocumentRequestDTO true "Thông tin giấy tờ"
// @Success 201 {object} response.DocumentResponseDTO "Created (verification_status: verified hoặc pending)"
// @Failure 400 {object} map[string]interface{} "Dữ liệu không hợp lệ hoặc ảnh chân dung không đạt yêu cầu"
// @Failure 404 {object} map[string]interface{} "Chưa có hồ sơ thí sinh"
// @Router /me/candidate-profile/documents [post]
func (h *Handler) UploadDocument(c *gin.Context) {
	var req request.UploadDocumentRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.DocType), "cmnd") ||
		(strings.EqualFold(strings.TrimSpace(req.DocType), "cccd") && utils.IsLegacyCMND9(strings.TrimSpace(req.DocNumber))) ||
		(req.Guardian != nil && utils.IsLegacyCMND9(strings.TrimSpace(req.Guardian.IDNumber))) {
		utils.BadRequest(c, utils.MsgDocumentExpired)
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	accountID := utils.MustAccountID(c)
	if !h.enforcePortraitCooldown(c, accountID) {
		return
	}

	doc, err := h.svc.UploadDocument(c.Request.Context(), accountID, req)
	if err != nil {
		var rejected *PortraitRejectedError
		var guardianErr *GuardianPolicyError
		switch {
		case errors.As(err, &rejected):
			h.recordPortraitRejection(c.Request.Context(), accountID)
			utils.BadRequest(c, rejected.Error())
		case errors.As(err, &guardianErr):
			utils.BadRequest(c, guardianErr.Error())
		case errors.Is(err, ErrInvalidIssueDate):
			utils.BadRequest(c, err.Error())
		case errors.Is(err, ErrCandidateProfileNotFound):
			utils.NotFound(c, err.Error())
		case errors.Is(err, ErrDuplicateDocumentNumber):
			utils.Conflict(c, err.Error())
		case errors.Is(err, exception.ErrOptimisticLockConflict):
			utils.OptimisticLockConflict(c)
		default:
			log.Printf("[candidate] upload document: %v", err)
			utils.InternalServerError(c, "Không thể lưu giấy tờ tùy thân")
		}
		return
	}
	h.clearPortraitRejections(c.Request.Context(), accountID)
	utils.Created(c, doc)
}

// ValidatePortrait POST /me/candidate-profile/validate-portrait
// @Summary Kiểm tra tính hợp lệ của ảnh chân dung
// @Description Phân tích ảnh chân dung qua AI và trả về kết quả đạt chuẩn hay vi phạm (màu nền, kính mắt, khuôn mặt, góc chụp, ánh sáng) trước khi lưu hồ sơ.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param body body request.ValidatePortraitRequestDTO true "URL ảnh chân dung cần kiểm tra"
// @Success 200 {object} response.PortraitValidationResponseDTO "Kết quả kiểm tra ảnh"
// @Failure 400 {object} map[string]interface{} "Dữ liệu không hợp lệ"
// @Router /me/candidate-profile/validate-portrait [post]
func (h *Handler) ValidatePortrait(c *gin.Context) {
	var req request.ValidatePortraitRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	accountID := utils.MustAccountID(c)
	if !h.enforcePortraitCooldown(c, accountID) {
		return
	}

	res, err := h.svc.ValidatePortrait(c.Request.Context(), req)
	if err != nil {
		log.Printf("[candidate] validate portrait: %v", err)
		utils.InternalServerError(c, "Không thể kiểm tra ảnh chân dung")
		return
	}
	if res.Valid {
		h.clearPortraitRejections(c.Request.Context(), accountID)
	} else {
		h.recordPortraitRejection(c.Request.Context(), accountID)
	}
	utils.OK(c, res)
}

// AdminListCandidates GET /admin/candidates
// @Summary Danh sách thí sinh (Admin)
// @Description Lọc, phân trang và xem danh sách toàn bộ thí sinh trên hệ thống.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.AdminListCandidatesRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/candidates [get]
func (h *Handler) AdminListCandidates(c *gin.Context) {
	var req request.AdminListCandidatesRequestDTO
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "Tham số truy vấn không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	items, meta, err := h.svc.AdminListCandidatesFiltered(c.Request.Context(), req)
	if err != nil {
		utils.InternalServerError(c, "Không thể tải danh sách hồ sơ")
		return
	}
	utils.OKWithMeta(c, items, &meta)
}

// AdminCandidateMetrics GET /admin/candidates/metrics
// @Summary Thống kê hồ sơ thí sinh (Admin)
// @Description Trả về tổng số hồ sơ và số lượng theo trạng thái giấy tờ mới nhất.
// @Tags Candidate
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/candidates/metrics [get]
func (h *Handler) AdminCandidateMetrics(c *gin.Context) {
	metrics, err := h.svc.AdminCandidateMetrics(c.Request.Context())
	if err != nil {
		utils.InternalServerError(c, "Không thể tải thống kê hồ sơ")
		return
	}
	utils.OK(c, metrics)
}

// AdminExportCandidates GET /admin/candidates/export
// @Summary Xuất danh sách thí sinh (Admin)
// @Description Xuất danh sách hồ sơ phù hợp với bộ lọc thành tệp PDF.
// @Tags Candidate
// @Produce application/pdf
// @Security BearerAuth
// @Param status query string false "Trạng thái giấy tờ: all, pending, verified, rejected (mặc định all)"
// @Param level query string false "Cấp độ HSK"
// @Param search query string false "Tìm theo họ tên hoặc CCCD"
// @Param exam_date query string true "Ngày thi của đợt thi, định dạng YYYY-MM-DD"
// @Success 200 {file} binary "Tệp PDF"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/candidates/export [get]
func (h *Handler) AdminExportCandidates(c *gin.Context) {
	var req request.AdminListCandidatesRequestDTO
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "Tham số truy vấn không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if _, err := time.Parse("2006-01-02", req.ExamDate); err != nil {
		utils.BadRequest(c, "Ngày thi không hợp lệ, định dạng đúng là YYYY-MM-DD")
		return
	}
	pdf, err := h.svc.AdminExportCandidates(c.Request.Context(), req)
	if err != nil {
		utils.InternalServerError(c, "Không thể xuất danh sách hồ sơ")
		return
	}
	filename := exportFilename(req.Status, req.ExamDate)
	c.DataFromReader(http.StatusOK, int64(len(pdf)), "application/pdf", bytes.NewReader(pdf), map[string]string{
		"Content-Disposition": `attachment; filename="` + filename + `"`,
	})
}

func exportFilename(status, examDate string) string {
	date, _ := time.Parse("2006-01-02", examDate)
	datePart := date.Format("02-01-2006")
	switch status {
	case "rejected":
		return "ds_ho_so_thi_sinh_tu_choi_" + datePart + ".pdf"
	case "pending":
		return "ds_ho_so_thi_sinh_cho_duyet_" + datePart + ".pdf"
	case "verified":
		return "ds_ho_so_thi_sinh_da_duyet_" + datePart + ".pdf"
	default:
		return "ds_thi_sinh_" + datePart + ".pdf"
	}
}

// AdminListDuplicates GET /admin/candidates/duplicates
// NOTE: This route must be registered BEFORE /admin/candidates/:id to avoid path conflict.
// @Summary AdminListDuplicates
// @Description Endpoint for AdminListDuplicates
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Success"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Router /admin/candidates/duplicates [get]
func (h *Handler) AdminListDuplicates(c *gin.Context) {
	items, err := h.svc.AdminListDuplicates(c.Request.Context())
	if err != nil {
		utils.InternalServerError(c, "Không thể kiểm tra hồ sơ trùng")
		return
	}
	utils.OK(c, items)
}

// AdminGetCandidate GET /admin/candidates/:id
// Zero-Trust PII Gateway: Raw identity image URLs (front, back, portrait) are withheld unless a valid
// 5-minute `X-PII-Access-Token` (issued by POST /api/v1/admin/verify-pin with `scope: "pii_access"`) is supplied.
func (h *Handler) AdminGetCandidate(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	var adminID int64
	if raw, exists := c.Get("user_id"); exists {
		if v, ok := raw.(int64); ok {
			adminID = v
		}
	}
	cand, err := h.svc.AdminGetCandidate(c.Request.Context(), id, adminID)
	if err != nil {
		utils.NotFound(c, err.Error())
		return
	}

	if h.jwtSecret != "" && (cand.LatestDocument != nil || cand.Guardian != nil) {
		piiToken := c.GetHeader(middleware.HeaderPIIAccessToken)
		if piiToken == "" {
			piiToken = c.Query("pii_token")
		}
		unlocked := middleware.VerifyPIIAccessToken(piiToken, h.jwtSecret, adminID)
		if cand.LatestDocument != nil {
			if !unlocked {
				cand.LatestDocument.FrontImageURL = ""
				cand.LatestDocument.BackImageURL = nil
				cand.LatestDocument.PortraitImageURL = ""
				cand.LatestDocument.PiiLocked = true
			} else {
				cand.LatestDocument.PiiLocked = false
			}
		}
		if cand.Guardian != nil {
			if !unlocked {
				cand.Guardian.IDNumber = MaskDocumentNumber(cand.Guardian.IDNumber)
				cand.Guardian.Phone = MaskPhoneNumber(cand.Guardian.Phone)
				cand.Guardian.FrontImageURL = ""
				cand.Guardian.BackImageURL = ""
				cand.Guardian.AuthorizationDocURL = nil
				cand.Guardian.PiiLocked = true
			} else {
				cand.Guardian.PiiLocked = false
			}
		}
	}
	utils.OK(c, cand)
}

// AdminReleaseCandidateLock DELETE /admin/candidates/:id/lock
func (h *Handler) AdminReleaseCandidateLock(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	if err := h.svc.AdminReleaseCandidateLock(c.Request.Context(), id, utils.MustAccountID(c)); err != nil {
		utils.Conflict(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đã giải phóng khóa xem hồ sơ"})
}

// AdminGetCandidateAuditLogs GET /admin/candidates/:id/audit-logs
func (h *Handler) AdminGetCandidateAuditLogs(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID thí sinh không hợp lệ")
		return
	}
	var req request.AdminCandidateAuditLogsRequestDTO
	if err := c.ShouldBindQuery(&req); err != nil {
		utils.BadRequest(c, "Tham số truy vấn không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	items, meta, err := h.svc.AdminGetCandidateAuditLogs(c.Request.Context(), id, req)
	if err != nil {
		utils.InternalServerError(c, "Không thể tải lịch sử thao tác của thí sinh")
		return
	}
	utils.OKWithMeta(c, items, &meta)
}

// AdminApproveDocument POST /admin/candidates/:id/approve
// @Summary Duyệt giấy tờ
// @Description Admin phê duyệt giấy tờ tùy thân của thí sinh.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int true "ID tham số định danh"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/candidates/:id/approve [post]
func (h *Handler) failReviewAction(c *gin.Context, err error) {
	var guardianErr *GuardianPolicyError
	switch {
	case errors.As(err, &guardianErr):
		utils.BadRequest(c, guardianErr.Error())
	case exception.IsOptimisticLockConflict(err):
		utils.OptimisticLockConflict(c)
	case errors.Is(err, ErrCandidateNotFound):
		utils.NotFound(c, err.Error())
	default:
		utils.Conflict(c, err.Error())
	}
}

func (h *Handler) AdminApproveDocument(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	var req utils.VersionRequestDTO
	if !utils.BindAndValidateVersion(c, &req, func() int { return req.Version }) {
		return
	}
	if err := h.svc.AdminApproveDocument(c.Request.Context(), utils.MustAccountID(c), id, req.Version); err != nil {
		h.failReviewAction(c, err)
		return
	}
	utils.OK(c, gin.H{"message": "Hồ sơ đã được duyệt"})
}

// AdminRejectDocument POST /admin/candidates/:id/reject
func (h *Handler) AdminRejectDocument(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	var req request.AdminRejectDocumentRequestDTO
	if !utils.BindAndValidateVersion(c, &req, func() int { return req.Version }) {
		return
	}
	if err := h.svc.AdminRejectDocument(c.Request.Context(), utils.MustAccountID(c), id, req); err != nil {
		h.failReviewAction(c, err)
		return
	}
	utils.OK(c, gin.H{"message": "Hồ sơ đã bị từ chối"})
}

// AdminRevokeApproval POST /admin/candidates/:id/revoke-approval
func (h *Handler) AdminRevokeApproval(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	var req request.AdminRevokeApprovalRequestDTO
	if !utils.BindAndValidateVersion(c, &req, func() int { return req.Version }) {
		return
	}
	if err := h.svc.AdminRevokeApproval(c.Request.Context(), utils.MustAccountID(c), id, req); err != nil {
		h.failReviewAction(c, err)
		return
	}
	utils.OK(c, gin.H{"message": "Đã thu hồi phê duyệt hồ sơ"})
}

// AdminReopenReview POST /admin/candidates/:id/reopen-review
func (h *Handler) AdminReopenReview(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID không hợp lệ")
		return
	}
	var req request.AdminReopenReviewRequestDTO
	if !utils.BindAndValidateVersion(c, &req, func() int { return req.Version }) {
		return
	}
	if err := h.svc.AdminReopenReview(c.Request.Context(), utils.MustAccountID(c), id, req); err != nil {
		h.failReviewAction(c, err)
		return
	}
	utils.OK(c, gin.H{"message": "Đã mở lại xét duyệt hồ sơ"})
}

// AdminMergeCandidates POST /admin/candidates/merge
func (h *Handler) AdminMergeCandidates(c *gin.Context) {
	var req request.AdminMergeCandidatesRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	res, err := h.svc.AdminMergeCandidates(c.Request.Context(), utils.MustAccountID(c), req)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidMergeTargets):
			utils.BadRequest(c, err.Error())
		case errors.Is(err, ErrCandidateNotFound):
			utils.NotFound(c, err.Error())
		default:
			utils.Conflict(c, err.Error())
		}
		return
	}
	utils.OK(c, res)
}

// AdminGetRoster GET /admin/exam-sessions/:id/roster
// @Summary Danh sách phòng thi
// @Description Admin xem danh sách thí sinh trong một phòng thi.
// @Tags Candidate
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int true "ID tham số định danh"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/exam-sessions/:id/roster [get]
func (h *Handler) AdminGetRoster(c *gin.Context) {
	id, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID ca thi không hợp lệ")
		return
	}
	items, err := h.svc.AdminGetRoster(c.Request.Context(), id)
	if err != nil {
		utils.InternalServerError(c, "Không thể tải danh sách điểm danh")
		return
	}
	utils.OK(c, items)
}

// ClearMyCache godoc
// @Summary      Xoá bộ nhớ đệm hồ sơ cá nhân
// @Description  Xoá cache hồ sơ và giấy tờ của thí sinh hiện tại trên Redis để phục vụ FE làm mới dữ liệu
// @Tags         Candidate
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  map[string]interface{} "Thành công"
// @Router       /me/candidate-profile/clear-cache [post]
func (h *Handler) ClearMyCache(c *gin.Context) {
	accountID := utils.MustAccountID(c)
	if err := h.svc.ClearMyCache(c.Request.Context(), accountID); err != nil {
		utils.InternalServerError(c, "Xóa bộ nhớ đệm hồ sơ thất bại")
		return
	}
	utils.OK(c, gin.H{"message": "Đã làm mới bộ nhớ đệm hồ sơ cá nhân"})
}

// AdminClearCache godoc
// @Summary      Xoá toàn bộ bộ nhớ đệm thí sinh (Admin)
// @Description  Xoá toàn bộ cache hồ sơ và giấy tờ thí sinh trên Redis để phục vụ FE/Admin làm mới dữ liệu
// @Tags         Candidate
// @Produce      json
// @Security     BearerAuth
// @Success      200  {object}  map[string]interface{} "Thành công"
// @Router       /admin/candidates/clear-cache [post]
func (h *Handler) AdminClearCache(c *gin.Context) {
	if err := h.svc.AdminClearCache(c.Request.Context()); err != nil {
		utils.InternalServerError(c, "Xóa toàn bộ bộ nhớ đệm thí sinh thất bại")
		return
	}
	utils.OK(c, gin.H{"message": "Đã làm mới toàn bộ bộ nhớ đệm thí sinh"})
}
