package services

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func localStorageForTest(t *testing.T) *S3Service {
	t.Helper()
	t.Setenv("STORAGE_BACKEND", "local")
	t.Setenv("STORAGE_LOCAL_DIR", t.TempDir())
	t.Setenv("STORAGE_PUBLIC_URL", "http://localhost:8081")
	t.Setenv("JWT_SECRET", strings.Repeat("local-test-secret-", 3))
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	s, err := NewS3Service()
	if err != nil {
		t.Fatal(err)
	}
	if !s.IsLocal() || s.s3Client != nil {
		t.Fatal("local storage must not construct an AWS client")
	}
	return s
}

func TestLocalStorageRoundTripAndSignedDownloads(t *testing.T) {
	s := localStorageForTest(t)
	source := filepath.Join(t.TempDir(), "input.pdf")
	contents := []byte("%PDF-1.4\nprivate resume\n%%EOF")
	if err := os.WriteFile(source, contents, 0600); err != nil {
		t.Fatal(err)
	}
	key, err := s.UploadFile(source, "resumes/example.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if key != "resumes/example.pdf" {
		t.Fatalf("history must retain stable key: %q", key)
	}
	if _, err := s.UploadFile(source, key); err == nil {
		t.Fatal("existing private files must not be overwritten")
	}
	data, err := s.DownloadBytes(key)
	if err != nil || string(data) != string(contents) {
		t.Fatalf("round trip: %q, %v", data, err)
	}
	now := time.Now()
	link, err := s.localDownloadURL(key, now)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if err := s.VerifyLocalDownload("example.pdf", q.Get("expires"), q.Get("signature"), now); err != nil {
		t.Fatal(err)
	}
	for _, filename := range []string{"other.pdf", "../example.pdf", "example.html"} {
		if err := s.VerifyLocalDownload(filename, q.Get("expires"), q.Get("signature"), now); err == nil {
			t.Fatalf("accepted tampered filename %q", filename)
		}
	}
	if err := s.VerifyLocalDownload("example.pdf", q.Get("expires"), "00", now); err == nil {
		t.Fatal("accepted invalid signature")
	}
	if err := s.VerifyLocalDownload("example.pdf", q.Get("expires"), q.Get("signature"), now.Add(6*time.Minute)); err == nil {
		t.Fatal("accepted expired link")
	}
	if err := s.DeleteFile(key); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DownloadBytes(key); !os.IsNotExist(err) {
		t.Fatalf("deleted file remains: %v", err)
	}
}

func TestLocalStorageRejectsPathsAndExternalOrigins(t *testing.T) {
	s := localStorageForTest(t)
	for _, key := range []string{"../private.pdf", "resumes/../private.pdf", "resumes/a/b.pdf", `resumes\test.pdf`, "resumes/test.pdf:secret", "resumes/%2e%2e.pdf", "resumes/test.txt", "C:/private.pdf", "https://example.com/private.pdf"} {
		if _, err := s.LocalKey(key); err == nil {
			t.Errorf("accepted unsafe key %q", key)
		}
	}
	for _, origin := range []string{"https://example.com", "http://localhost:8081/path", "http://localhost:8081?token=x", "http://user@localhost:8081"} {
		t.Setenv("STORAGE_PUBLIC_URL", origin)
		if _, err := NewS3Service(); err == nil {
			t.Errorf("accepted invalid local origin %q", origin)
		}
	}
}

func TestLocalStorageSymlinkCannotEscape(t *testing.T) {
	s := localStorageForTest(t)
	outside := filepath.Join(t.TempDir(), "private.pdf")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(s.localDir, "resumes", "escape.pdf")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := s.DownloadBytes("resumes/escape.pdf"); err == nil {
		t.Fatal("followed a symlink outside private storage")
	}
}

func TestStorageBackendMustBeExplicit(t *testing.T) {
	t.Setenv("STORAGE_BACKEND", "typo")
	if _, err := NewS3Service(); err == nil {
		t.Fatal("unknown backend silently fell back")
	}
	t.Setenv("STORAGE_BACKEND", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	if _, err := NewS3Service(); err == nil {
		t.Fatal("default must still require real AWS configuration")
	}
}
