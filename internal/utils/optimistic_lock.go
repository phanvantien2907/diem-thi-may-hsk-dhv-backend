package utils

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"
	"github.com/hskvinh/backend/internal/exception"
)

// VersionRequestDTO is a reusable request payload for Admin action endpoints that previously
// accepted an empty body and now require an optimistic lock `version` guard.
type VersionRequestDTO struct {
	Version int `json:"version" binding:"required,min=1" validate:"required,min=1"`
}

// QueryRowExecutor abstracts *sql.DB and *sql.Tx for optimistic lock disambiguation queries.
type QueryRowExecutor interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// OptimisticLockConflict sends the canonical HTTP 409 OPTIMISTIC_LOCK_CONFLICT JSON envelope.
func OptimisticLockConflict(c *gin.Context) {
	ConflictWithCode(c, exception.CodeOptimisticLockConflict, exception.MsgOptimisticLockConflict)
}

// IsVersionValidationError checks whether a validator/binding error stems from the `Version` field.
func IsVersionValidationError(err error) bool {
	if err == nil {
		return false
	}
	var ve validator.ValidationErrors
	if errors.As(err, &ve) {
		for _, fe := range ve {
			if strings.EqualFold(fe.Field(), "Version") {
				return true
			}
		}
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "'version'") || strings.Contains(msg, "field:version")
}

// BindAndValidateVersion binds JSON into req, validates struct tags (including `version >= 1`),
// and writes a Vietnamese HTTP 400 Bad Request when binding or validation fails.
func BindAndValidateVersion(c *gin.Context, req any, versionVal func() int) bool {
	if err := c.ShouldBindJSON(req); err != nil {
		// Only a *well-formed* body missing/invalid `version` gets the dedicated message;
		// malformed JSON keeps the generic message (and the version-specific case below).
		if IsVersionValidationError(err) {
			BadRequest(c, exception.MsgInvalidVersion)
			return false
		}
		BadRequest(c, "Dữ liệu yêu cầu không hợp lệ")
		return false
	}
	if versionVal != nil && versionVal() < 1 {
		BadRequest(c, exception.MsgInvalidVersion)
		return false
	}
	if err := Validate.Struct(req); err != nil {
		if IsVersionValidationError(err) {
			BadRequest(c, exception.MsgInvalidVersion)
			return false
		}
		BadRequest(c, err.Error())
		return false
	}
	return true
}

// DisambiguateZeroRows checks whether the target row still exists (non-deleted) when an atomic
// `UPDATE ... WHERE id = $1 AND version = $2` affects 0 rows:
//   - Row does not exist -> returns notFoundErr (HTTP 404).
//   - Row exists (with a different version) -> returns exception.ErrOptimisticLockConflict (HTTP 409).
func DisambiguateZeroRows(ctx context.Context, q QueryRowExecutor, existsSQL string, id int64, notFoundErr error) error {
	var exists bool
	if err := q.QueryRowContext(ctx, existsSQL, id).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return notFoundErr
	}
	return exception.ErrOptimisticLockConflict
}
