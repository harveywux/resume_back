package controllers

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"resumeai/services"
	"strings"
	"testing"
)

func TestLocalResumeDownloadRequiresSignedCapability(t *testing.T) {
	t.Setenv("STORAGE_BACKEND", "local")
	t.Setenv("STORAGE_LOCAL_DIR", t.TempDir())
	t.Setenv("STORAGE_PUBLIC_URL", "http://localhost:8081")
	t.Setenv("JWT_SECRET", strings.Repeat("local-signing-test-", 3))
	storage, err := services.NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "input.pdf")
	contents := "%PDF-1.4\nprivate test\n%%EOF"
	if err := os.WriteFile(source, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	key, err := storage.UploadFile(source, "resumes/private.pdf")
	if err != nil {
		t.Fatal(err)
	}
	link, err := storage.GeneratePresignedURL(key)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(link)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	c := NewResumeController(nil, nil, storage)
	r.GET("/api/resume/file/:filename", c.DownloadLocalFile)
	for _, tc := range []struct {
		target string
		want   int
	}{
		{u.RequestURI(), http.StatusOK},
		{"/api/resume/file/private.pdf", http.StatusForbidden},
		{strings.Replace(u.RequestURI(), "private.pdf", "other.pdf", 1), http.StatusForbidden},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.target, nil))
		if w.Code != tc.want {
			t.Errorf("got %d, want %d", w.Code, tc.want)
		}
		if tc.want == http.StatusOK {
			if w.Body.String() != contents {
				t.Error("download content differs")
			}
			if w.Header().Get("Cache-Control") != "private, no-store" {
				t.Error("private download can be cached")
			}
		}
	}
}
