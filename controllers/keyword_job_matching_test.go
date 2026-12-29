package controllers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"resumeai/models"
	"resumeai/services"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type recordingKeywordMatcher struct {
	calls chan services.ResumeJobMatchInput
}

func (m recordingKeywordMatcher) MatchAndStore(_ context.Context, in services.ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
	m.calls <- in
	return []*models.ResumeJobMatchRecord{{JobTitle: "Data Analyst", JobLocation: "Seattle, WA", FitReasons: []string{"SQL"}}}, nil
}

func TestKeywordControllerUsesAuthenticatedUserAndNoAIRefinement(t *testing.T) {
	t.Setenv("ENABLE_KEYWORD_JOB_MATCHING", "true")
	rec := recordingKeywordMatcher{calls: make(chan services.ResumeJobMatchInput, 2)}
	jc := &JobsController{matcher: rec}
	request := func(id int) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/jobs/matches", strings.NewReader(
			`{"user_id":42,"quickMode":true,"skills":{"tools":["SQL","Tableau"]},"experience":[{"jobTitle":"Accountant"}],"education":"BA"}`))
		if id > 0 {
			c.Set("user_id", id)
		}
		jc.ComputeMatches(c)
		return w
	}
	require.Equal(t, http.StatusUnauthorized, request(0).Code)
	require.Empty(t, rec.calls)
	w := request(17)
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, true, body["keywordOnly"])
	require.Equal(t, false, body["aiFilterPending"])
	require.Equal(t, float64(1), body["count"])
	require.Len(t, rec.calls, 1)
	got := <-rec.calls
	require.Equal(t, 17, got.UserID)
	require.Equal(t, []string{"SQL", "Tableau"}, got.Skills)
	require.Equal(t, "Accountant", got.Experience)
	require.NotEmpty(t, got.ResumeHash)
	require.Equal(t, got.ResumeHash, body["resumeHash"])
}
