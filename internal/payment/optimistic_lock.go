package payment

import (
	"errors"

	"github.com/hskvinh/backend/internal/exception"
)

// assertPaymentVersion enforces the optimistic-lock contract for Admin payment actions.
// The caller must already hold the payment row (SELECT ... FOR UPDATE) so the comparison is
// race-free; a mismatch means another admin (or a webhook/PayOS callback) changed the row.
func assertPaymentVersion(current, expected int) error {
	if expected < 1 {
		return errors.New(exception.MsgInvalidVersion)
	}
	if current != expected {
		return exception.ErrOptimisticLockConflict
	}
	return nil
}
