package services

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func filesystemStorageForTest(t *testing.T) *S3Service {
	t.Helper()
	t.Setenv("STORAGE_BACKEND", "filesystem")
	t.Setenv("STORAGE_FILESYSTEM_DIR", t.TempDir())
	t.Setenv("STORAGE_PUBLIC_URL", "")
	t.Setenv("STORAGE_SIGNING_KEY", strings.Repeat("filesystem-test-key-", 3))
	t.Setenv("JWT_SECRET", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	s, err := NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsLocal() || s.BackendName() != "filesystem" || s.s3Client != nil {
		t.Fatal("filesystem must use private disk operations without an AWS client")
	}
	return s
}

func TestFilesystemStorageSameOriginAndPersistence(t *testing.T) {
	s := filesystemStorageForTest(t)
	source := filepath.Join(t.TempDir(), "input.pdf")
	contents := []byte("%PDF-1.4\nprivate filesystem resume\n%%EOF")
	if err := os.WriteFile(source, contents, 0600); err != nil {
		t.Fatal(err)
	}
	key, err := s.UploadFile(source, "resumes/private.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if key != "resumes/private.pdf" {
		t.Fatalf("expected durable object key, got %q", key)
	}
	if _, err := s.UploadFile(source, key); err == nil {
		t.Fatal("existing private resume was overwritten")
	}
	now := time.Now()
	link, err := s.localDownloadURL(key, now)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(link, "/api/resume/file/") || strings.HasPrefix(link, "//") {
		t.Fatalf("download must be a relative same-origin URL: %q, %v", link, err)
	}
	for _, origin := range []string{"http://203.0.113.10", "https://resume.example"} {
		base, _ := url.Parse(origin)
		resolved := base.ResolveReference(u)
		if resolved.Host != base.Host || resolved.Scheme != base.Scheme {
			t.Fatalf("download escaped the browser origin: %s", resolved)
		}
	}
	// Simulate a service restart and independent rotation of JWT credentials.
	t.Setenv("JWT_SECRET", "different-jwt-secret")
	restarted, err := NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	data, err := restarted.DownloadBytes(key)
	if err != nil || string(data) != string(contents) {
		t.Fatalf("private file did not survive service recreation: %v", err)
	}
	q := u.Query()
	if err := restarted.VerifyLocalDownload("private.pdf", q.Get("expires"), q.Get("signature"), now); err != nil {
		t.Fatalf("valid download failed after restart: %v", err)
	}
	if _, err := restarted.LocalKey(link); err != nil {
		t.Fatalf("same-origin link cannot be resolved to a private key: %v", err)
	}
	if err := restarted.VerifyLocalDownload("other.pdf", q.Get("expires"), q.Get("signature"), now); err == nil {
		t.Fatal("download capability accepted a different file")
	}
	if err := restarted.VerifyLocalDownload("private.pdf", q.Get("expires"), q.Get("signature"), now.Add(6*time.Minute)); err == nil {
		t.Fatal("expired download capability was accepted")
	}
	t.Setenv("STORAGE_SIGNING_KEY", strings.Repeat("rotated-download-key-", 3))
	rotated, err := NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	if err := rotated.VerifyLocalDownload("private.pdf", q.Get("expires"), q.Get("signature"), now); err == nil {
		t.Fatal("rotating the download key did not invalidate old capabilities")
	}
	if err := restarted.DeleteFile(key); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.DownloadBytes(key); !os.IsNotExist(err) {
		t.Fatalf("deleted resume remains accessible: %v", err)
	}
}

func TestFilesystemStorageRejectsUnsafeConfigurationAndKeys(t *testing.T) {
	s := filesystemStorageForTest(t)
	for _, key := range []string{"../private.pdf", "resumes/../private.pdf", "resumes/a/b.pdf", `resumes\private.pdf`, "resumes/private.pdf:secret", "resumes/%2e%2e.pdf", "https://example.com/api/resume/file/private.pdf", "//example.com/api/resume/file/private.pdf"} {
		if _, err := s.LocalKey(key); err == nil {
			t.Errorf("accepted unsafe filesystem key %q", key)
		}
	}
	for _, tc := range []struct{ name, variable, value string }{
		{"missing directory", "STORAGE_FILESYSTEM_DIR", ""},
		{"relative directory", "STORAGE_FILESYSTEM_DIR", "files"},
		{"missing key", "STORAGE_SIGNING_KEY", ""},
		{"short key", "STORAGE_SIGNING_KEY", "short"},
		{"public origin", "STORAGE_PUBLIC_URL", "http://203.0.113.10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.variable, tc.value)
			if _, err := NewS3Service(); err == nil {
				t.Fatalf("accepted invalid %s", tc.variable)
			}
		})
	}
	t.Chdir(t.TempDir())
	abs, err := filepath.Abs("static/private")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STORAGE_FILESYSTEM_DIR", abs)
	if _, err := NewS3Service(); err == nil {
		t.Fatal("accepted private files beneath the public static directory")
	}
}
