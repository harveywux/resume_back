package services

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const localDownloadLifetime = 5 * time.Minute
const maxLocalFileSize = 25 << 20

var localResumeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*\.(pdf|html)$`)

// IsLocal identifies private disk storage (development local or VM filesystem).
// Existing callers use it to disable public static files and require signed downloads.
func (s *S3Service) IsLocal() bool { return s != nil && s.localDir != "" }

func newLocalStorage() (*S3Service, error) {
	return newDiskStorage("local")
}

func newFilesystemStorage() (*S3Service, error) {
	return newDiskStorage("filesystem")
}

func newDiskStorage(backend string) (*S3Service, error) {
	directoryVariable, secretVariable := "STORAGE_LOCAL_DIR", "JWT_SECRET"
	if backend == "filesystem" {
		directoryVariable, secretVariable = "STORAGE_FILESYSTEM_DIR", "STORAGE_SIGNING_KEY"
	}
	dir := strings.TrimSpace(os.Getenv(directoryVariable))
	if dir == "" {
		return nil, fmt.Errorf("%s is required for %s storage", directoryVariable, backend)
	}
	if backend == "filesystem" && !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("STORAGE_FILESYSTEM_DIR must be an absolute path on persistent storage")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	publicURL := strings.TrimRight(strings.TrimSpace(os.Getenv("STORAGE_PUBLIC_URL")), "/")
	if backend == "filesystem" {
		// Relative links follow the browser's origin and reverse proxy; never trust
		// Host / X-Forwarded-* headers to choose where a download capability goes.
		if publicURL != "" {
			return nil, fmt.Errorf("filesystem storage uses same-origin URLs; leave STORAGE_PUBLIC_URL unset")
		}
	} else {
		if publicURL == "" {
			publicURL = "http://localhost:8081"
		}
		u, err := url.Parse(publicURL)
		if err != nil {
			return nil, fmt.Errorf("invalid STORAGE_PUBLIC_URL")
		}
		ip := net.ParseIP(u.Hostname())
		if (u.Scheme != "http" && u.Scheme != "https") || (u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback())) || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("STORAGE_PUBLIC_URL must be a loopback HTTP origin")
		}
	}
	secret := os.Getenv(secretVariable)
	if len(secret) < 32 {
		return nil, fmt.Errorf("%s storage requires %s of at least 32 characters", backend, secretVariable)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create private storage: %w", err)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	staticDir, _ := filepath.Abs("static")
	if resolved, resolveErr := filepath.EvalSymlinks(staticDir); resolveErr == nil {
		staticDir = resolved
	}
	if rel, relErr := filepath.Rel(staticDir, dir); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s must be outside the public static directory", directoryVariable)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := root.Mkdir("resumes", 0700); err != nil && !os.IsExist(err) {
		return nil, err
	}
	info, err := root.Lstat("resumes")
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("local resumes directory must be a real directory")
	}
	return &S3Service{localDir: dir, publicURL: publicURL, signingKey: []byte(secret), diskBackend: backend}, nil
}

// LocalKey accepts only our flat resume namespace, never arbitrary paths or URLs.
func (s *S3Service) LocalKey(reference string) (string, error) {
	if !s.IsLocal() {
		return "", fmt.Errorf("local storage is disabled")
	}
	key := reference
	if strings.HasPrefix(reference, s.publicURL+"/api/resume/file/") {
		u, err := url.Parse(reference)
		if err != nil {
			return "", fmt.Errorf("invalid local file reference")
		}
		key = "resumes/" + strings.TrimPrefix(u.Path, "/api/resume/file/")
	}
	name := strings.TrimPrefix(key, "resumes/")
	if key != "resumes/"+name || !localResumeName.MatchString(name) || strings.Contains(name, "..") {
		return "", fmt.Errorf("invalid local resume key")
	}
	return key, nil
}

func (s *S3Service) uploadLocalFile(source, reference string) (string, error) {
	key, err := s.LocalKey(reference)
	if err != nil {
		return "", err
	}
	src, err := os.Open(source)
	if err != nil {
		return "", err
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > maxLocalFileSize {
		return "", fmt.Errorf("resume must be a regular file of at most 25 MiB")
	}
	root, err := os.OpenRoot(s.localDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	dst, err := root.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	n, copyErr := io.Copy(dst, io.LimitReader(src, maxLocalFileSize+1))
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil || n > maxLocalFileSize {
		_ = root.Remove(key)
		return "", fmt.Errorf("could not save local resume")
	}
	// Persist the stable key, not an expiring download link, in history.
	return key, nil
}

func (s *S3Service) downloadLocalBytes(reference string) ([]byte, error) {
	key, err := s.LocalKey(reference)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(s.localDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(key)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular resume file")
	}
	file, err := root.Open(key)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular resume file")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxLocalFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxLocalFileSize {
		return nil, fmt.Errorf("resume exceeds 25 MiB")
	}
	return data, nil
}

func (s *S3Service) localSignature(key, expires string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	fmt.Fprintf(mac, "local-resume-download\n%s\n%s", key, expires)
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *S3Service) localDownloadURL(reference string, now time.Time) (string, error) {
	key, err := s.LocalKey(reference)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(s.localDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Lstat(key)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("resume not found")
	}
	expires := strconv.FormatInt(now.Add(localDownloadLifetime).Unix(), 10)
	return s.publicURL + "/api/resume/file/" + strings.TrimPrefix(key, "resumes/") + "?expires=" + expires + "&signature=" + s.localSignature(key, expires), nil
}

// VerifyLocalDownload binds the short-lived capability to exactly one file.
func (s *S3Service) VerifyLocalDownload(filename, expires, signature string, now time.Time) error {
	key, err := s.LocalKey("resumes/" + filename)
	if err != nil {
		return err
	}
	deadline, err := strconv.ParseInt(expires, 10, 64)
	if err != nil || deadline <= now.Unix() || deadline > now.Add(localDownloadLifetime+30*time.Second).Unix() {
		return fmt.Errorf("download link expired or invalid")
	}
	got, err := hex.DecodeString(signature)
	if err != nil {
		return fmt.Errorf("invalid download signature")
	}
	want, _ := hex.DecodeString(s.localSignature(key, expires))
	if !hmac.Equal(got, want) {
		return fmt.Errorf("invalid download signature")
	}
	return nil
}
