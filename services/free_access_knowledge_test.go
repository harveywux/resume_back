package services

import (
	"testing"

	"resumeai/models"

	"github.com/stretchr/testify/require"
)

func TestFreeAccessReplacesLegacyPlanGuidanceWithoutChangingOtherArticles(t *testing.T) {
	entries := []models.KnowledgeEntry{
		{Category: "product", Title: "HiHired Pricing Plans", Content: "Weekly quota"},
		{Category: "product", Title: "Account and Membership", Content: "Upgrade your account"},
		{Category: "product", Title: "PDF Export and Templates", Content: "Export instructions"},
		{Category: "interview", Title: "Account and Membership", Content: "Different topic"},
	}
	applyCurrentPricing(entries)
	require.Equal(t, FreeAccessSummary, entries[0].Content)
	require.Equal(t, FreeAccessSummary, entries[1].Content)
	require.Equal(t, "Export instructions", entries[2].Content)
	require.Equal(t, "Different topic", entries[3].Content)
}
