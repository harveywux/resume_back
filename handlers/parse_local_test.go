package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocalOfflineParseNeverCallsAI(t *testing.T) {
	t.Setenv("LOCAL_OFFLINE", "true")
	withParseResumeStubs(t, func(string, float64) (string, error) {
		t.Fatal("offline parsing attempted AI")
		return "", nil
	}, func(string) map[string]interface{} {
		t.Fatal("plain text should not need Python fallback")
		return nil
	})
	w := httptest.NewRecorder()
	setupParseResumeTestRouter().ServeHTTP(w, newResumeUploadRequest(t, "resume.txt", sampleResumeText()))
	if w.Code != http.StatusOK {
		t.Fatalf("parse returned %d: %s", w.Code, w.Body.String())
	}
	body := decodeJSONBody(t, w)
	if body["method"] != "simple_fallback" {
		t.Fatalf("unexpected parse method: %v", body["method"])
	}
	structured := body["structured"].(map[string]interface{})
	if structured["email"] != "jane@example.com" {
		t.Fatalf("contact info not parsed: %v", structured["email"])
	}
}
