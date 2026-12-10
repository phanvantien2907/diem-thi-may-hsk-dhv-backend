package auth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/hskvinh/backend/internal/auth/dto/request"
	"github.com/hskvinh/backend/internal/utils"
)

// Handler wires HTTP requests to the auth Service.
type Handler struct{ svc *Service }

// NewHandler creates an auth Handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// Register POST /auth/register
// @Summary Đăng ký tài khoản
// @Description Tạo một tài khoản thí sinh mới trong hệ thống (hỗ trợ cả CMND 9 số và CCCD 12 số).
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body request.RegisterRequestDTO true "Dữ liệu yêu cầu"
// @Success 201 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 409 {object} map[string]interface{} "Tài khoản đã tồn tại"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/register [post]
func (h *Handler) Register(c *gin.Context) {
	var req request.RegisterRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	req.Cccd = strings.TrimSpace(req.Cccd)
	req.FullName = strings.TrimSpace(req.FullName)
	req.Email = strings.TrimSpace(req.Email)
	req.Phone = strings.TrimSpace(req.Phone)

	if !request.IsValidIDNumber(req.Cccd) {
		utils.BadRequest(c, "Số CMND/CCCD không hợp lệ (phải bao gồm đúng 9 hoặc 12 chữ số)")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	acc, err := h.svc.Register(c.Request.Context(), req)
	if err != nil {
		if errors.Is(err, ErrDuplicateCCCD) || errors.Is(err, ErrDuplicateEmail) || err.Error() == "tài khoản đã tồn tại" {
			utils.Conflict(c, err.Error())
			return
		}
		utils.InternalServerError(c, err.Error())
		return
	}
	utils.Created(c, gin.H{
		"account": acc,
		"message": "Tài khoản đã được tạo thành công.",
	})
}

// Login POST /auth/login
// @Summary Đăng nhập
// @Description Xác thực người dùng bằng CMND (9 số), CCCD (12 số) hoặc Email và trả về JWT Tokens (Access/Refresh).
// @Tags Auth
// @Accept json
// @Produce json
// @Param request body request.LoginRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Thông tin đăng nhập không chính xác"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/login [post]
func (h *Handler) Login(c *gin.Context) {
	var req request.LoginRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	req.Identifier = strings.TrimSpace(req.Identifier)
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if !request.ValidateLoginIdentifier(req.Identifier) {
		utils.BadRequest(c, "Số CMND/CCCD đăng nhập phải bao gồm đúng 9 hoặc 12 chữ số")
		return
	}
	ip := c.ClientIP()
	device := c.GetHeader("User-Agent")

	tokens, err := h.svc.Login(c.Request.Context(), req, ip, device)
	if err != nil {
		if errors.Is(err, ErrAccountDisabled) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "ACCOUNT_DEACTIVATED",
				"message": "Tài khoản của bạn đã bị vô hiệu hóa. Vui lòng liên hệ Quản trị viên để được hỗ trợ.",
				"msg":     "Tài khoản của bạn đã bị vô hiệu hóa. Vui lòng liên hệ Quản trị viên để được hỗ trợ.",
				"data":    nil,
			})
			return
		}
		if errors.Is(err, ErrAccountAdminLocked) {
			c.JSON(http.StatusForbidden, gin.H{
				"success": false,
				"code":    "ACCOUNT_LOCKED_CONTACT_ADMIN",
				"message": ErrAccountAdminLocked.Error(),
				"msg":     ErrAccountAdminLocked.Error(),
				"data":    nil,
			})
			return
		}
		utils.Unauthorized(c, err.Error())
		return
	}
	utils.OK(c, tokens)
}

// RefreshToken POST /auth/refresh
// @Summary Làm mới Token
// @Description Sử dụng Refresh Token để cấp lại Access Token mới khi hết hạn.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.RefreshTokenRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 401 {object} map[string]interface{} "Token không hợp lệ hoặc đã hết hạn"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/refresh [post]
func (h *Handler) RefreshToken(c *gin.Context) {
	var req request.RefreshTokenRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	tokens, err := h.svc.RefreshToken(c.Request.Context(), req)
	if err != nil {
		utils.Unauthorized(c, err.Error())
		return
	}
	utils.OK(c, tokens)
}

// ChangePassword PATCH /me/password
// @Summary Đổi mật khẩu
// @Description Thay đổi mật khẩu của người dùng đang đăng nhập.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.ChangePasswordRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me/password [patch]
func (h *Handler) ChangePassword(c *gin.Context) {
	var req request.ChangePasswordRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.ChangePassword(c.Request.Context(), utils.MustAccountID(c), req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đổi mật khẩu thành công"})
}

// ForceChangePassword POST /auth/force-password-change
// @Summary Bắt buộc đổi mật khẩu
// @Description Sử dụng cho nhân viên đổi mật khẩu tạm thời lần đầu đăng nhập.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.ForceChangePasswordRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/force-password-change [post]
func (h *Handler) ForceChangePassword(c *gin.Context) {
	var req request.ForceChangePasswordRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.ForceChangePassword(c.Request.Context(), req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đổi mật khẩu thành công, vui lòng đăng nhập lại"})
}

// ListSessions GET /me/sessions
// @Summary Danh sách phiên đăng nhập
// @Description Lấy danh sách các phiên đăng nhập (thiết bị) hiện tại của người dùng.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me/sessions [get]
func (h *Handler) ListSessions(c *gin.Context) {
	sessions, err := h.svc.ListSessions(c.Request.Context(), utils.MustAccountID(c))
	if err != nil {
		utils.InternalServerError(c, err.Error())
		return
	}
	utils.OK(c, sessions)
}

// DeleteSession DELETE /me/sessions/:id
func (h *Handler) DeleteSession(c *gin.Context) {
	sessionID, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID phiên đăng nhập không hợp lệ")
		return
	}
	if err := h.svc.Logout(c.Request.Context(), utils.MustAccountID(c), sessionID); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đã đăng xuất khỏi thiết bị"})
}

// Logout POST /auth/logout
// @Summary Đăng xuất (1 phiên)
// @Description Đăng xuất khỏi thiết bị hiện tại bằng session_id.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/logout [post]
func (h *Handler) Logout(c *gin.Context) {
	var body struct {
		SessionID int64 `json:"session_id" validate:"required,min=1"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(body); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.Logout(c.Request.Context(), utils.MustAccountID(c), body.SessionID); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đăng xuất thành công"})
}

// LogoutAll POST /auth/logout-all
// @Summary Đăng xuất (tất cả)
// @Description Đăng xuất khỏi toàn bộ các thiết bị (xóa tất cả session).
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /auth/logout-all [post]
func (h *Handler) LogoutAll(c *gin.Context) {
	if err := h.svc.LogoutAll(c.Request.Context(), utils.MustAccountID(c)); err != nil {
		utils.InternalServerError(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đã đăng xuất khỏi tất cả thiết bị"})
}

// Me GET /me
// @Summary Tài khoản của tôi
// @Description Lấy thông tin tài khoản của người dùng đang đăng nhập (dựa trên token).
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 401 {object} map[string]interface{} "Unauthorized"
// @Failure 404 {object} map[string]interface{} "Not Found"
// @Router /me [get]
func (h *Handler) Me(c *gin.Context) {
	acc, err := h.svc.GetAccount(c.Request.Context(), utils.MustAccountID(c))
	if err != nil {
		utils.NotFound(c, err.Error())
		return
	}
	utils.OK(c, acc)
}

// UpdateMe PUT /me
// @Summary Cập nhật thông tin cá nhân
// @Description Cập nhật các thông tin cơ bản của tài khoản đang đăng nhập.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.UpdateAccountRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me [put]
func (h *Handler) UpdateMe(c *gin.Context) {
	var req request.UpdateAccountRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	acc, err := h.svc.UpdateAccount(c.Request.Context(), utils.MustAccountID(c), req)
	if err != nil {
		if errors.Is(err, ErrDuplicateEmail) {
			utils.Conflict(c, err.Error())
			return
		}
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, acc)
}

// DeleteMe DELETE /me
// @Summary Xóa tài khoản cá nhân
// @Description Yêu cầu vô hiệu hóa (soft-delete) tài khoản của chính mình (yêu cầu xác nhận danh tính và mật khẩu).
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.DeactivateMyAccountRequestDTO true "Dữ liệu xác nhận"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 409 {object} map[string]interface{} "Đang có đăng ký ca thi đã thanh toán"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /me [delete]
func (h *Handler) DeleteMe(c *gin.Context) {
	var req request.DeactivateMyAccountRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Vui lòng cung cấp thông tin xác nhận vô hiệu hóa tài khoản (confirm_identity, password)")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.SoftDeleteAccountMe(c.Request.Context(), utils.MustAccountID(c), req); err != nil {
		switch {
		case errors.Is(err, ErrDeactivationBlockedByPaidRegistration):
			utils.Conflict(c, err.Error())
		case errors.Is(err, ErrAccountNotFound):
			utils.NotFound(c, err.Error())
		case errors.Is(err, ErrInvalidPassword):
			utils.Unauthorized(c, err.Error())
		default:
			utils.BadRequest(c, err.Error())
		}
		return
	}
	utils.OK(c, gin.H{"message": "Đã vô hiệu hóa tài khoản và thu hồi toàn bộ phiên đăng nhập"})
}

// AdminDeleteAccount DELETE /admin/delete-account/:id (and POST /admin/accounts/:id/deactivate)
func (h *Handler) AdminDeleteAccount(c *gin.Context) {
	targetID, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID tài khoản không hợp lệ")
		return
	}
	var req request.DeactivateAccountByAdminRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Vui lòng cung cấp thông tin xác nhận vô hiệu hóa tài khoản (confirm_account_id, confirm_identity, reason)")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.SoftDeleteAccountByAdmin(c.Request.Context(), utils.MustAccountID(c), targetID, req); err != nil {
		switch {
		case errors.Is(err, ErrDeactivationBlockedByPaidRegistration):
			utils.Conflict(c, err.Error())
		case errors.Is(err, ErrAccountNotFound):
			utils.NotFound(c, err.Error())
		default:
			utils.BadRequest(c, err.Error())
		}
		return
	}
	utils.OK(c, gin.H{"message": "Đã vô hiệu hóa tài khoản và thu hồi toàn bộ phiên đăng nhập"})
}

// AdminDeactivateCandidate POST /admin/candidates/:id/deactivate
func (h *Handler) AdminDeactivateCandidate(c *gin.Context) {
	targetID, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID thí sinh không hợp lệ")
		return
	}
	var req request.DeactivateAccountByAdminRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Vui lòng cung cấp thông tin xác nhận vô hiệu hóa tài khoản (confirm_account_id, confirm_identity, reason)")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.DeactivateCandidateByAdmin(c.Request.Context(), utils.MustAccountID(c), targetID, req); err != nil {
		switch {
		case errors.Is(err, ErrDeactivationBlockedByPaidRegistration):
			utils.Conflict(c, err.Error())
		case errors.Is(err, ErrAccountNotFound):
			utils.NotFound(c, err.Error())
		default:
			utils.BadRequest(c, err.Error())
		}
		return
	}
	utils.OK(c, gin.H{"message": "Đã vô hiệu hóa tài khoản và thu hồi toàn bộ phiên đăng nhập"})
}

// AdminReactivateAccount POST /admin/accounts/:id/reactivate
func (h *Handler) AdminReactivateAccount(c *gin.Context) {
	targetID, ok := utils.ParamID(c, "id")
	if !ok {
		utils.BadRequest(c, "ID tài khoản không hợp lệ")
		return
	}
	var req request.ReactivateAccountByAdminRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	if err := h.svc.ReactivateAccountByAdmin(c.Request.Context(), utils.MustAccountID(c), targetID, req); err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			utils.NotFound(c, err.Error())
			return
		}
		utils.BadRequest(c, err.Error())
		return
	}
	utils.OK(c, gin.H{"message": "Đã kích hoạt lại tài khoản thành công"})
}

// CreateStaffAccount POST /admin/staff-accounts
// @Summary Tạo tài khoản nhân viên
// @Description Admin tạo tài khoản cho nhân viên/cán bộ. Trả về mật khẩu tạm.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.CreateStaffRequestDTO true "Dữ liệu yêu cầu"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Dữ liệu yêu cầu không hợp lệ"
// @Failure 401 {object} map[string]interface{} "Chưa xác thực (Thiếu token hoặc token hết hạn)"
// @Failure 403 {object} map[string]interface{} "Không có quyền truy cập"
// @Failure 409 {object} map[string]interface{} "Tài khoản đã tồn tại"
// @Failure 500 {object} map[string]interface{} "Lỗi hệ thống nội bộ"
// @Router /admin/staff-accounts [post]
func (h *Handler) CreateStaffAccount(c *gin.Context) {
	var req request.CreateStaffRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := utils.Validate.Struct(req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	acc, tempPass, err := h.svc.CreateStaffAccount(c.Request.Context(), req, utils.MustAccountID(c))
	if err != nil {
		if errors.Is(err, ErrDuplicateCCCD) || errors.Is(err, ErrDuplicateEmail) || err.Error() == "tài khoản đã tồn tại" {
			utils.Conflict(c, err.Error())
			return
		}
		utils.InternalServerError(c, err.Error())
		return
	}
	// Return temp password so admin can deliver it to the staff member
	utils.Created(c, gin.H{
		"account":       acc,
		"temp_password": tempPass,
		"message":       "Tài khoản nhân viên đã được tạo. Nhân viên phải đổi mật khẩu khi đăng nhập lần đầu.",
	})
}

// GetAdminPinStatus GET /admin/me/pin/status
// @Summary Kiểm tra trạng thái mã PIN bảo mật 6 số của Admin
// @Description Kiểm tra xem Admin đã thiết lập mã PIN 6 số chưa và trạng thái khóa chống spam hiện tại.
// @Tags Auth
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Thành công"
// @Router /admin/me/pin/status [get]
func (h *Handler) GetAdminPinStatus(c *gin.Context) {
	status, err := h.svc.GetAdminPinStatus(c.Request.Context(), utils.MustAccountID(c))
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			utils.NotFound(c, err.Error())
			return
		}
		utils.InternalServerError(c, err.Error())
		return
	}
	utils.OK(c, status)
}

// SetupAdminPin POST /admin/me/pin/setup
// @Summary Thiết lập hoặc đổi mã PIN bảo mật 6 số (Admin)
// @Description Băm mã PIN 6 số bằng bcrypt và lưu vào bảng accounts để mở khóa dữ liệu nhạy cảm PII.
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.SetupAdminPinRequestDTO true "Mã PIN 6 số"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Router /admin/me/pin/setup [post]
func (h *Handler) SetupAdminPin(c *gin.Context) {
	var req request.SetupAdminPinRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return
	}
	if err := h.svc.SetupAdminPin(c.Request.Context(), utils.MustAccountID(c), req); err != nil {
		switch {
		case errors.Is(err, ErrInvalidPassword):
			utils.Unauthorized(c, err.Error())
		case errors.Is(err, ErrAccountNotFound):
			utils.NotFound(c, err.Error())
		default:
			utils.BadRequest(c, err.Error())
		}
		return
	}
	utils.OK(c, gin.H{
		"has_pin": true,
		"message": "Đã thiết lập mã PIN bảo mật 6 số thành công.",
	})
}

// VerifyAdminPin POST /admin/verify-pin
// @Summary Xác thực mã PIN bảo mật 6 số và cấp pii_access_token (TTL 5 phút)
// @Description Kiểm tra mã PIN 6 số (chống dò mã: sai 5 lần khóa 15 phút) và trả về JWT pii_access_token (scope="pii_access", TTL 5 phút).
// @Tags Auth
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body request.VerifyAdminPinRequestDTO true "Mã PIN 6 số"
// @Success 200 {object} map[string]interface{} "Thành công"
// @Failure 400 {object} map[string]interface{} "Chưa thiết lập PIN hoặc sai định dạng"
// @Failure 401 {object} map[string]interface{} "Mã PIN không chính xác"
// @Failure 429 {object} map[string]interface{} "Nhập sai quá 5 lần — tạm khóa 15 phút"
// @Router /admin/verify-pin [post]
func (h *Handler) VerifyAdminPin(c *gin.Context) {
	var req request.VerifyAdminPinRequestDTO
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, "Vui lòng nhập mã PIN gồm đúng 6 chữ số")
		return
	}
	res, err := h.svc.VerifyAdminPin(c.Request.Context(), utils.MustAccountID(c), req)
	if err != nil {
		var lockoutErr *PinLockoutError
		var invalidErr *PinInvalidError
		switch {
		case errors.As(err, &lockoutErr):
			utils.TooManyRequests(c, lockoutErr.Error())
		case errors.As(err, &invalidErr):
			utils.Unauthorized(c, invalidErr.Error())
		case errors.Is(err, ErrPinNotConfigured), errors.Is(err, ErrInvalidPinFormat):
			utils.BadRequest(c, err.Error())
		case errors.Is(err, ErrAccountNotFound):
			utils.NotFound(c, err.Error())
		default:
			utils.InternalServerError(c, err.Error())
		}
		return
	}
	utils.OK(c, res)
}
