package exception

import "errors"

const (
	// CodeOptimisticLockConflict is the canonical machine-readable error code returned on HTTP 409
	// when an update fails the `WHERE id = $1 AND version = $2` optimistic concurrency check.
	CodeOptimisticLockConflict = "OPTIMISTIC_LOCK_CONFLICT"

	// MsgOptimisticLockConflict is the standard Vietnamese message displayed to administrators on stale writes.
	MsgOptimisticLockConflict = "Dữ liệu đã được cập nhật bởi quản trị viên khác. Vui lòng tải lại dữ liệu mới nhất và thử lại."

	// MsgInvalidVersion is returned on HTTP 400 when `version` is missing or < 1 in an Admin update payload.
	MsgInvalidVersion = "Trường version là bắt buộc và phải là số nguyên lớn hơn hoặc bằng 1."
)

// ErrOptimisticLockConflict signals a stale `version` detected during an atomic update.
var ErrOptimisticLockConflict = errors.New(MsgOptimisticLockConflict)

// IsOptimisticLockConflict reports whether err is (or wraps) ErrOptimisticLockConflict.
func IsOptimisticLockConflict(err error) bool {
	return errors.Is(err, ErrOptimisticLockConflict)
}
