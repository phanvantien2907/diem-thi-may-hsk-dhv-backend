package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hskvinh/backend/internal/middleware"
)

func TestCORSPreflightAllowsCustomOCRHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.CORS([]string{"http://localhost:5173"}))
	r.POST("/api/v1/cccd/extract", func(c *gin.Context) { c.Status(http.StatusAccepted) })
	r.POST("/api/v1/cccd/upload", func(c *gin.Context) { c.Status(http.StatusAccepted) })

	for _, path := range []string{"/api/v1/cccd/extract", "/api/v1/cccd/upload"} {
		req := httptest.NewRequest(http.MethodOptions, path, nil)
		req.Header.Set("Origin", "http://localhost:5173")
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "Authorization, X-Source-Image-Hash, X-Force-Rescan, X-Request-ID, Idempotency-Key")

		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusNoContent && w.Code != http.StatusOK {
			t.Fatalf("%s: expected 204 or 200 on OPTIONS preflight, got %d", path, w.Code)
		}

		if gotOrigin := w.Header().Get("Access-Control-Allow-Origin"); gotOrigin != "http://localhost:5173" {
			t.Fatalf("%s: expected Access-Control-Allow-Origin=http://localhost:5173, got %q", path, gotOrigin)
		}

		allowHeaders := w.Header().Get("Access-Control-Allow-Headers")
		for _, required := range []string{
			"Authorization",
			"Content-Type",
			"X-Request-ID",
			"Idempotency-Key",
			"X-Source-Image-Hash",
			"X-Force-Rescan",
		} {
			if !strings.Contains(allowHeaders, required) {
				t.Fatalf("%s: expected Access-Control-Allow-Headers %q to contain %q", path, allowHeaders, required)
			}
		}
	}
}
