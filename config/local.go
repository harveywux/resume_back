package config

import (
	"fmt"
	"os"
	"strings"
)

func LocalOffline() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("LOCAL_OFFLINE")), "true")
}

// KeywordJobMatchingEnabled permits local scoring against the job database.
// This does not authorize any network calls, email, or other integrations.
func KeywordJobMatchingEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("ENABLE_KEYWORD_JOB_MATCHING")), "true")
}

// A public deployment can run without third-party integrations while keeping
// production storage, HTTPS, and normal account authentication enabled.
func ExternalServicesDisabled() bool {
	return LocalOffline() || strings.EqualFold(strings.TrimSpace(os.Getenv("DISABLE_EXTERNAL_SERVICES")), "true")
}

// ValidateLocalOffline refuses cloud credentials instead of substituting fake ones.
// It runs before any clients are constructed and never reads credential files.
func ValidateLocalOffline() error {
	if !LocalOffline() {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(os.Getenv("STORAGE_BACKEND")), "local") {
		return fmt.Errorf("LOCAL_OFFLINE requires STORAGE_BACKEND=local")
	}
	for _, key := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_SHARED_CREDENTIALS_FILE",
		"GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "GCP_PRIVATE_KEY", "GCP_CLIENT_EMAIL",
		"STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET", "SMTP_HOST", "SMTP_USERNAME", "SMTP_PASSWORD",
	} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return fmt.Errorf("LOCAL_OFFLINE refuses configured %s; unset it for this process", key)
		}
	}
	return nil
}
