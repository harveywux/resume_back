package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestLocalResumeGenerationCleansIntermediates(t *testing.T) {
	for _, tc := range []struct {
		name         string
		backend      string
		renderFails  bool
		storageFails bool
		wantStatus   int
	}{
		{"local success", "local", false, false, http.StatusOK},
		{"local render failure", "local", true, false, http.StatusInternalServerError},
		{"local storage failure", "local", false, true, http.StatusInternalServerError},
		{"filesystem success", "filesystem", false, false, http.StatusOK},
		{"filesystem render failure", "filesystem", true, false, http.StatusInternalServerError},
		{"filesystem storage failure", "filesystem", false, true, http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("STORAGE_BACKEND", tc.backend)
			storageDir := t.TempDir()
			t.Setenv("STORAGE_LOCAL_DIR", storageDir)
			t.Setenv("STORAGE_FILESYSTEM_DIR", storageDir)
			t.Setenv("STORAGE_PUBLIC_URL", "http://localhost:8081")
			t.Setenv("JWT_SECRET", strings.Repeat("test-local-cleanup-", 3))
			t.Setenv("STORAGE_SIGNING_KEY", strings.Repeat("test-filesystem-cleanup-", 3))
			if tc.backend == "filesystem" {
				t.Setenv("STORAGE_PUBLIC_URL", "")
			}
			if tc.storageFails {
				t.Setenv("JWT_SECRET", "")
				t.Setenv("STORAGE_SIGNING_KEY", "")
			}
			oldGenerator, oldMatcher := htmlResumeGenerator, resumeJobMatcher
			t.Cleanup(func() { htmlResumeGenerator, resumeJobMatcher = oldGenerator, oldMatcher })
			resumeJobMatcher = nil
			var outputPath string
			const contents = "<html>synthetic private resume</html>"
			htmlResumeGenerator = func(_ string, _ map[string]interface{}, target string) error {
				outputPath = target
				if err := os.WriteFile(target, []byte(contents), 0600); err != nil {
					return err
				}
				// A renderer can leave more than one intermediate file.
				if err := os.WriteFile(filepath.Join(filepath.Dir(target), "intermediate.pdf"), []byte("test"), 0600); err != nil {
					return err
				}
				if tc.renderFails {
					return fmt.Errorf("synthetic renderer failure")
				}
				return nil
			}
			router := gin.New()
			router.POST("/api/resume/generate", GenerateResume)
			request := httptest.NewRequest(http.MethodPost, "/api/resume/generate", bytes.NewBufferString(`{"name":"Synthetic User","format":"classic"}`))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.wantStatus {
				t.Fatalf("status %d, expected %d: %s", response.Code, tc.wantStatus, response.Body.String())
			}
			if outputPath == "" {
				t.Fatal("renderer was not invoked")
			}
			if _, err := os.Stat(filepath.Dir(outputPath)); !os.IsNotExist(err) {
				t.Fatalf("generation temp directory survived the request: %v", err)
			}
			if _, err := os.Stat("static"); !os.IsNotExist(err) {
				t.Fatalf("local generation wrote to repository static: %v", err)
			}
			if tc.wantStatus == http.StatusOK {
				data, err := os.ReadFile(filepath.Join(storageDir, "resumes", filepath.Base(outputPath)))
				if err != nil || string(data) != contents {
					t.Fatalf("final private storage copy missing: %v", err)
				}
				var payload map[string]interface{}
				if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(payload["filePath"].(string), "/api/resume/file/") {
					t.Fatalf("download did not use private storage: %v", payload["filePath"])
				}
			}
		})
	}
}
