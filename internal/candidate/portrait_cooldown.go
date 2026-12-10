package candidate

import (
	"context"
	"log"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hskvinh/backend/internal/utils"
)

// itoa renders a non-negative account id for Redis keys without pulling strconv into the
// handler file (kept local to the cooldown module).
func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	neg := v < 0
	if neg {
		v = -v
	}
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Portrait rejection cooldown (security hardening plan §4).
//
// The portrait validator calls Google Vision on every request, so a candidate who keeps
// submitting rejected photos can burn API quota. After 5 consecutive rejections inside a
// 10-minute window the endpoint returns HTTP 429 for 5 minutes. Everything is best effort:
// if Redis is disabled/unavailable the cooldown simply does not apply (fail-open).

const (
	portraitRejectKeyPrefix = "hsk:cand:portrait_reject:"
	portraitBlockKeyPrefix  = "hsk:cand:portrait_block:"
	portraitRejectWindow    = 10 * time.Minute
	portraitRejectThreshold = 5
	portraitBlockTTL        = 5 * time.Minute
	portraitCooldownMessage = "Bạn đã gửi ảnh chân dung không hợp lệ quá nhiều lần. Vui lòng thử lại sau 5 phút."
)

// portraitCooldownActive reports whether the account is currently rate-limited.
func (h *Handler) portraitCooldownActive(ctx context.Context, accountID int64) bool {
	if h.svc == nil || h.svc.cacheSvc == nil || accountID <= 0 {
		return false
	}
	var blocked bool
	found, err := h.svc.cacheSvc.Get(ctx, portraitBlockKeyPrefix+itoa(accountID), &blocked)
	if err != nil {
		log.Printf("[candidate] portrait cooldown read error account_id=%d: %v", accountID, err)
		return false // fail-open
	}
	return found && blocked
}

// recordPortraitRejection increments the rejection counter and arms the cooldown at the
// threshold. Returns the new counter value (0 when Redis is unavailable).
func (h *Handler) recordPortraitRejection(ctx context.Context, accountID int64) int {
	if h.svc == nil || h.svc.cacheSvc == nil || accountID <= 0 {
		return 0
	}
	key := portraitRejectKeyPrefix + itoa(accountID)
	var count int
	if found, err := h.svc.cacheSvc.Get(ctx, key, &count); err != nil {
		log.Printf("[candidate] portrait rejection read error account_id=%d: %v", accountID, err)
		return 0
	} else if !found {
		count = 0
	}
	count++
	if err := h.svc.cacheSvc.Set(ctx, key, count, portraitRejectWindow); err != nil {
		log.Printf("[candidate] portrait rejection write error account_id=%d: %v", accountID, err)
		return count
	}
	if count >= portraitRejectThreshold {
		_ = h.svc.cacheSvc.Set(ctx, portraitBlockKeyPrefix+itoa(accountID), true, portraitBlockTTL)
		log.Printf("[candidate] portrait cooldown armed account_id=%d rejections=%d", accountID, count)
	}
	return count
}

// clearPortraitRejections resets the counter after a valid portrait.
func (h *Handler) clearPortraitRejections(ctx context.Context, accountID int64) {
	if h.svc == nil || h.svc.cacheSvc == nil || accountID <= 0 {
		return
	}
	_ = h.svc.cacheSvc.Delete(ctx, portraitRejectKeyPrefix+itoa(accountID))
}

// enforcePortraitCooldown writes the 429 response and returns false when blocked.
func (h *Handler) enforcePortraitCooldown(c *gin.Context, accountID int64) bool {
	if !h.portraitCooldownActive(c.Request.Context(), accountID) {
		return true
	}
	utils.TooManyRequests(c, portraitCooldownMessage)
	return false
}
