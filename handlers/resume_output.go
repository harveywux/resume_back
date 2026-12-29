package handlers

import (
	"os"
	"strings"
)

func usesPrivateDiskStorage() bool {
	backend := strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_BACKEND")))
	return backend == "local" || backend == "filesystem"
}

// resumeOutputDirectory isolates intermediate HTML/PDF files for private disk
// storage. Only the private storage copy survives the request; S3 retains its
// existing static-directory behavior.
func resumeOutputDirectory() (string, func(), error) {
	if usesPrivateDiskStorage() {
		dir, err := os.MkdirTemp("", "hihired-resume-")
		if err != nil {
			return "", nil, err
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
	const dir = "./static"
	if err := os.MkdirAll(dir, os.ModePerm); err != nil {
		return "", nil, err
	}
	return dir, func() {}, nil
}
