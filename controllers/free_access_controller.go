package controllers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// FreeAccessController preserves the read APIs used by older clients without
// consulting a payment provider, creating a subscription or metering usage.
// A nil quota means unlimited. Request rate and authentication limits still apply.
type FreeAccessController struct{}

func NewFreeAccessController() *FreeAccessController { return &FreeAccessController{} }

const freePlan = "free"

func freeUsage() gin.H {
	return gin.H{
		"can_generate": true,
		"unlimited":    true,
		"limit":        nil,
		"remaining":    nil,
		"total_used":   nil,
		"period":       nil,
		"reset_date":   nil,
	}
}

func freeAccess() gin.H {
	return gin.H{
		"display_name":  "Free",
		"price":         0,
		"resume_limit":  nil,
		"resume_period": nil,
		"unlimited":     true,
	}
}

func (*FreeAccessController) GetPlans(c *gin.Context) {
	plan := freeAccess()
	plan["name"] = freePlan
	plan["features"] = gin.H{"features": []string{"Unlimited resumes", "All templates", "PDF export"}}
	c.JSON(http.StatusOK, gin.H{"plans": []gin.H{plan}})
}

// The identity always comes from the authenticated route, never a user_id query.
func signedIn(c *gin.Context) bool {
	if c.GetInt("user_id") <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "User not authenticated"})
		return false
	}
	return true
}

func (*FreeAccessController) GetCurrentSubscription(c *gin.Context) {
	if !signedIn(c) {
		return
	}
	plan := freeAccess()
	plan["plan_name"] = freePlan
	plan["status"] = freePlan
	plan["cancel_at_period_end"] = false
	plan["current_period_start"] = nil
	plan["current_period_end"] = nil
	c.JSON(http.StatusOK, gin.H{"subscription": plan, "usage": freeUsage()})
}

func (*FreeAccessController) GetUsageStats(c *gin.Context) {
	if signedIn(c) {
		c.JSON(http.StatusOK, gin.H{"usage": freeUsage()})
	}
}

func (*FreeAccessController) CheckResumeLimit(c *gin.Context) {
	if signedIn(c) {
		c.JSON(http.StatusOK, freeUsage())
	}
}

func (*FreeAccessController) GetAdStatus(c *gin.Context) {
	if signedIn(c) {
		c.JSON(http.StatusOK, gin.H{"can_watch_ad": false, "cooldown_remaining_seconds": 0})
	}
}

// BillingDisabled is also used for obsolete reward and webhook endpoints.
// Returning Gone makes it clear to older clients that no action was taken.
func (*FreeAccessController) BillingDisabled(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusGone, gin.H{
		"code":  "BILLING_DISABLED",
		"error": "HiHired is free. Billing and ad rewards are disabled.",
	})
}
