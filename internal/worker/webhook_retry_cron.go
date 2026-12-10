package worker

import (
	"context"
	"log"
	"time"

	"github.com/hskvinh/backend/internal/payment"
)

// WebhookRetryCron replays PayOS webhooks whose DB side-effect failed transiently
// (security hardening plan §3). PayOS stops retrying after 200 OK, so this worker is the
// safety net that guarantees every verified webhook eventually lands.
type WebhookRetryCron struct {
	paySvc   *payment.Service
	interval time.Duration
	batch    int
}

// NewWebhookRetryCron creates the cron. interval <= 0 falls back to 30s.
func NewWebhookRetryCron(paySvc *payment.Service, interval time.Duration) *WebhookRetryCron {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	return &WebhookRetryCron{paySvc: paySvc, interval: interval, batch: 20}
}

// Start blocks until ctx is cancelled. Launch as: go cron.Start(ctx)
func (c *WebhookRetryCron) Start(ctx context.Context) {
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	log.Printf("[worker] webhook-retry cron started (interval=%s)", c.interval)

	for {
		select {
		case <-ctx.Done():
			log.Println("[worker] webhook-retry cron stopped")
			return
		case <-ticker.C:
			c.tick(ctx)
		}
	}
}

func (c *WebhookRetryCron) tick(ctx context.Context) {
	completed, requeued, dead, err := c.paySvc.ProcessPendingWebhookRetries(ctx, c.batch)
	if err != nil {
		log.Printf("[worker] webhook-retry error: %v", err)
		return
	}
	if completed > 0 || requeued > 0 || dead > 0 {
		log.Printf("[worker] webhook-retry: completed=%d requeued=%d dead_letter=%d", completed, requeued, dead)
	}
}
