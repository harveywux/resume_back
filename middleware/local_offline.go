package middleware

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"resumeai/config"
	"strings"
)

func serviceUnavailable(c *gin.Context) {
	if config.LocalOffline() {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "This feature is unavailable in local offline mode", "code": "LOCAL_OFFLINE"})
		return
	}
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "This integration is not configured.", "code": "INTEGRATION_UNAVAILABLE"})
}

// RequireCloud is attached to the existing AI route group. Disabled features
// report their limitation; local development does not fabricate AI responses.
func RequireCloud() gin.HandlerFunc {
	return func(c *gin.Context) {
		if config.ExternalServicesDisabled() && c.Request.URL.Path != "/api/resume/parse" {
			serviceUnavailable(c)
			return
		}
		c.Next()
	}
}

// LocalOfflineFeatures blocks other explicit cloud entry points while keeping
// local account, resume editing, history, PDF storage and read-only data usable.
func LocalOfflineFeatures() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !config.ExternalServicesDisabled() {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		blocked := false
		for _, prefix := range []string{
			"/api/internal/", "/api/admin/gemini/", "/api/admin/gcp/", "/api/admin/benchmark/",
			"/api/admin/job-match-notifier/", "/api/admin/jobs/embeddings/", "/api/admin/jobs/classify/",
		} {
			if strings.HasPrefix(path, prefix) {
				blocked = true
			}
		}
		for _, exact := range []string{
			"/api/auth/google", "/api/contact", "/api/resume/copilot", "/api/resume/tailor", "/api/jobs/explain-fit",
			"/api/subscription/checkout", "/api/subscription/cancel", "/api/subscription/change-plan", "/api/subscription/portal", "/api/subscription/confirm",
			"/api/webhook/stripe", "/api/stripe/webhook",
		} {
			if path == exact {
				blocked = true
			}
		}
		if c.Request.Method == http.MethodPost && (path == "/api/jobs/matches" || strings.HasPrefix(path, "/api/admin/jobs/companies")) {
			blocked = true
		}
		if blocked {
			serviceUnavailable(c)
			return
		}
		c.Next()
	}
}
