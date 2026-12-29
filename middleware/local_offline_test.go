package middleware

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalOfflineFeatureBoundaries(t *testing.T) {
	t.Setenv("LOCAL_OFFLINE", "true")
	t.Setenv("ENABLE_KEYWORD_JOB_MATCHING", "false")
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		path    string
		blocked bool
	}{
		{"/api/auth/register", false}, {"/api/user/save", false}, {"/api/resume/history/upload", false},
		{"/api/auth/google", true}, {"/api/admin/jobs/companies/1/sync", true}, {"/api/internal/job-match-notifier/run", true},
		// Retired billing routes have local 410 handlers even when integrations are disabled.
		{"/api/subscription/checkout", false}, {"/api/stripe/webhook", false}, {"/api/resume/generate-pdf", false},
		{"/api/jobs/matches", true},
	} {
		r := gin.New()
		r.Use(LocalOfflineFeatures())
		r.POST(tc.path, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, tc.path, nil))
		want := http.StatusNoContent
		if tc.blocked {
			want = http.StatusServiceUnavailable
		}
		if w.Code != want {
			t.Errorf("%s got %d, want %d", tc.path, w.Code, want)
		}
	}
	for _, path := range []string{"/api/resume/parse", "/api/assistant/chat"} {
		r := gin.New()
		r.Use(RequireCloud())
		r.POST(path, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		want := http.StatusServiceUnavailable
		if path == "/api/resume/parse" {
			want = http.StatusNoContent
		}
		if w.Code != want {
			t.Errorf("%s got %d", path, w.Code)
		}
	}
}

func TestKeywordModeOpensOnlyLocalMatching(t *testing.T) {
	t.Setenv("DISABLE_EXTERNAL_SERVICES", "true")
	t.Setenv("ENABLE_KEYWORD_JOB_MATCHING", "true")
	for _, path := range []string{"/api/jobs/matches", "/api/jobs/explain-fit", "/api/auth/google",
		"/api/admin/jobs/companies/1/sync", "/api/admin/job-match-notifier/run-all"} {
		r := gin.New()
		r.Use(LocalOfflineFeatures())
		r.POST(path, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		want := http.StatusServiceUnavailable
		if path == "/api/jobs/matches" {
			want = http.StatusNoContent
		}
		if w.Code != want {
			t.Errorf("%s got %d, want %d", path, w.Code, want)
		}
	}
}
