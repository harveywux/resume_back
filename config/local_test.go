package config

import "testing"

func TestLocalOfflineRejectsCredentials(t *testing.T) {
	t.Setenv("LOCAL_OFFLINE", "true")
	t.Setenv("STORAGE_BACKEND", "local")
	keys := []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_SHARED_CREDENTIALS_FILE", "GEMINI_API_KEY", "GOOGLE_API_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "GCP_PRIVATE_KEY", "GCP_CLIENT_EMAIL", "STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET", "SMTP_HOST", "SMTP_USERNAME", "SMTP_PASSWORD"}
	for _, key := range keys {
		t.Setenv(key, "")
	}
	if err := ValidateLocalOffline(); err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		t.Setenv(key, "must-not-be-used")
		if err := ValidateLocalOffline(); err == nil {
			t.Errorf("accepted %s in offline mode", key)
		}
		t.Setenv(key, "")
	}
	t.Setenv("STORAGE_BACKEND", "s3")
	if err := ValidateLocalOffline(); err == nil {
		t.Fatal("offline mode accepted S3")
	}
	t.Setenv("LOCAL_OFFLINE", "false")
	if err := ValidateLocalOffline(); err != nil {
		t.Fatalf("production config changed: %v", err)
	}
}
