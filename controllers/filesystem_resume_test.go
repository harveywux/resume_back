package controllers

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"resumeai/models"
	"resumeai/services"
)

// This SQL fixture exercises the real model's user-filtered history query while
// keeping the storage authorization test independent of an external database.
type privateHistoryConnector struct{}
type privateHistoryDriver struct{}
type privateHistoryConn struct{}
type privateHistoryRows struct{ available bool }

func (privateHistoryConnector) Connect(context.Context) (driver.Conn, error) {
	return privateHistoryConn{}, nil
}
func (privateHistoryConnector) Driver() driver.Driver         { return privateHistoryDriver{} }
func (privateHistoryDriver) Open(string) (driver.Conn, error) { return privateHistoryConn{}, nil }
func (privateHistoryConn) Prepare(string) (driver.Stmt, error) {
	return nil, fmt.Errorf("unexpected prepare")
}
func (privateHistoryConn) Close() error { return nil }
func (privateHistoryConn) Begin() (driver.Tx, error) {
	return nil, fmt.Errorf("unexpected transaction")
}
func (privateHistoryConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "FROM resume_history") || !strings.Contains(query, "WHERE user_id = $1") || len(args) != 1 {
		return nil, fmt.Errorf("history lookup must be scoped to the authenticated user")
	}
	return &privateHistoryRows{available: args[0].Value == int64(42)}, nil
}
func (*privateHistoryRows) Columns() []string {
	return []string{"id", "user_id", "resume_name", "s3_path", "generated_at", "created_at"}
}
func (*privateHistoryRows) Close() error { return nil }
func (r *privateHistoryRows) Next(values []driver.Value) error {
	if !r.available {
		return io.EOF
	}
	r.available = false
	copy(values, []driver.Value{int64(1), int64(42), "Private Resume", "resumes/private.pdf", time.Now(), time.Now()})
	return nil
}

func TestFilesystemDownloadIssuanceRequiresOwnership(t *testing.T) {
	t.Setenv("STORAGE_BACKEND", "filesystem")
	t.Setenv("STORAGE_FILESYSTEM_DIR", t.TempDir())
	t.Setenv("STORAGE_PUBLIC_URL", "")
	t.Setenv("STORAGE_SIGNING_KEY", strings.Repeat("filesystem-http-test-", 3))
	storage, err := services.NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "input.pdf")
	const contents = "%PDF-1.4\nprivate resume\n%%EOF"
	if err := os.WriteFile(source, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.UploadFile(source, "resumes/private.pdf"); err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(privateHistoryConnector{})
	t.Cleanup(func() { _ = db.Close() })
	history := models.NewResumeHistoryModel(db)
	controller := NewResumeController(history, services.NewResumeService(history, storage), storage)
	gin.SetMode(gin.TestMode)
	var userID int
	router := gin.New()
	router.GET("/api/resume/download/:filename", func(c *gin.Context) {
		if userID > 0 {
			c.Set("user_id", userID)
		}
		controller.DownloadResume(c)
	})
	router.GET("/api/resume/file/:filename", controller.DownloadLocalFile)
	var download string
	for _, tc := range []struct{ user, status int }{{0, http.StatusUnauthorized}, {99, http.StatusNotFound}, {42, http.StatusOK}} {
		userID = tc.user
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://203.0.113.10/api/resume/download/private.pdf", nil)
		req.Header.Set("X-Forwarded-Host", "attacker.example")
		router.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("user %d: got %d, want %d", userID, w.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			if w.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal("signed URL response can be cached")
			}
			var payload struct {
				URL string `json:"downloadUrl"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
				t.Fatal(err)
			}
			download = payload.URL
			if !strings.HasPrefix(download, "/api/resume/file/") || strings.HasPrefix(download, "//") {
				t.Fatalf("expected same-origin download, got %q", download)
			}
		}
	}
	for _, tc := range []struct {
		target string
		status int
	}{
		{"/api/resume/file/private.pdf", http.StatusForbidden},
		{strings.Replace(download, "private.pdf", "other.pdf", 1), http.StatusForbidden},
		{download, http.StatusOK},
	} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://203.0.113.10"+tc.target, nil))
		if w.Code != tc.status {
			t.Fatalf("download status %d, want %d", w.Code, tc.status)
		}
		if tc.status == http.StatusOK {
			if w.Body.String() != contents || w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
				t.Fatal("private response content or privacy headers missing")
			}
		}
	}
}
