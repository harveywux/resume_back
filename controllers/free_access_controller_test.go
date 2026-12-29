package controllers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func freeAccessRequest(t *testing.T, handler gin.HandlerFunc, userID int, method, path string, wantStatus int) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, path, nil)
	if userID > 0 {
		c.Set("user_id", userID)
	}
	handler(c)
	require.Equal(t, wantStatus, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body
}

func TestFreeAccessRequiresSessionEvenWithUserIDQuery(t *testing.T) {
	ac := NewFreeAccessController()
	for path, handler := range map[string]gin.HandlerFunc{
		"/api/subscription/current":     ac.GetCurrentSubscription,
		"/api/subscription/usage":       ac.GetUsageStats,
		"/api/subscription/check-limit": ac.CheckResumeLimit,
		"/api/ads/status":               ac.GetAdStatus,
	} {
		t.Run(path, func(t *testing.T) {
			body := freeAccessRequest(t, handler, 0, http.MethodGet, path+"?user_id=24", http.StatusUnauthorized)
			require.NotContains(t, body, "usage")
			require.NotContains(t, body, "can_generate")
		})
	}
}

func TestFreePlanIsPublicAndHasNoPaidTiers(t *testing.T) {
	body := freeAccessRequest(t, NewFreeAccessController().GetPlans, 0, http.MethodGet, "/api/plans", http.StatusOK)
	plans := body["plans"].([]any)
	require.Len(t, plans, 1)
	plan := plans[0].(map[string]any)
	require.Equal(t, "free", plan["name"])
	require.Equal(t, float64(0), plan["price"])
	require.Equal(t, true, plan["unlimited"])
	require.Nil(t, plan["resume_limit"])
}

func TestFreeAccessNeverConsumesCreditsOrRequiresAdRewards(t *testing.T) {
	ac := NewFreeAccessController()
	for _, id := range []int{7, 7, 12} {
		current := freeAccessRequest(t, ac.GetCurrentSubscription, id, http.MethodGet, "/api/subscription/current", http.StatusOK)
		plan := current["subscription"].(map[string]any)
		require.Equal(t, "free", plan["plan_name"])
		require.Equal(t, "free", plan["status"])
		require.Equal(t, float64(0), plan["price"])
		require.Nil(t, plan["current_period_end"])
		require.Nil(t, plan["resume_limit"])
		usage := freeAccessRequest(t, ac.GetUsageStats, id, http.MethodGet, "/api/subscription/usage", http.StatusOK)
		limit := freeAccessRequest(t, ac.CheckResumeLimit, id, http.MethodGet, "/api/subscription/check-limit?user_id=999", http.StatusOK)
		require.Equal(t, current["usage"], limit)
		require.Equal(t, usage["usage"], limit)
		require.Equal(t, true, limit["can_generate"])
		require.Equal(t, true, limit["unlimited"])
		for _, key := range []string{"limit", "remaining", "reset_date"} {
			require.Contains(t, limit, key)
			require.Nil(t, limit[key])
		}
		ads := freeAccessRequest(t, ac.GetAdStatus, id, http.MethodGet, "/api/ads/status", http.StatusOK)
		require.Equal(t, false, ads["can_watch_ad"])
	}
}

func TestFreeAccessRejectsObsoletePaymentsAndRewards(t *testing.T) {
	ac := NewFreeAccessController()
	body := freeAccessRequest(t, ac.BillingDisabled, 7, http.MethodPost, "/api/subscription/checkout", http.StatusGone)
	require.Equal(t, "BILLING_DISABLED", body["code"])
	require.NotContains(t, body, "checkout_url")
	require.NotContains(t, body, "success")
}
