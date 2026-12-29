package services

import (
	"context"
	"testing"

	"resumeai/models"

	"github.com/stretchr/testify/require"
)

func TestKeywordProfileUsesJSONValuesAndWordBoundaries(t *testing.T) {
	p := keywordProfileFor(ResumeJobMatchInput{
		Experience: `[{"jobTitle":"Developer","description":"Built APIs with Go and PostgreSQL","startDate":"2025"}]`,
		Skills:     []string{`{"languages":["Java", "C++", "C#"],"tools":"K8s, React.js"}`},
	})
	require.ElementsMatch(t, []string{"golang", "postgresql", "java", "c++", "c#", "kubernetes", "react"}, p.skills)
	irrelevant := &models.JobPosting{Title: "Copywriter", Description: "JavaScript, cargo, targets and go-to-market. We go beyond expectations."}
	require.Zero(t, p.score(irrelevant, "").score)
	hit := p.score(&models.JobPosting{Title: "Go Programmer", Description: "Postgres, Kubernetes, ReactJS and C++."}, "")
	require.ElementsMatch(t, []string{"golang", "postgresql", "kubernetes", "react", "c++"}, hit.skills)
	require.NotEmpty(t, hit.reasons)
	require.Equal(t, []string{"React", "SQL"}, MatchFieldValues(`{"id":"not a skill","email":"ignore@test","a":"React","b":["SQL"]}`))
}

func TestKeywordRankingRequiresEvidenceAndDeduplicates(t *testing.T) {
	t.Setenv("ENABLE_KEYWORD_JOB_MATCHING", "true")
	job := func(id int64, title, url string) *models.JobPosting {
		return &models.JobPosting{ID: id, CompanyID: int(id), Title: title, JobURL: url, IsActive: true, Location: "Seattle, WA"}
	}
	jobs := []*models.JobPosting{
		job(1, "Operations Analyst", "https://test/1"),
		job(2, "Backend Engineer", "https://test/2"),
		job(3, "Backend Engineer", "https://test/2/"),
		job(4, "Electrical Engineer", "https://test/4"),
		job(5, "Backend Engineer Intern", "https://test/5"),
		job(6, "Backend Engineer", "https://test/6"),
		job(7, "Backend Engineer", "https://test/7"),
	}
	jobs[0].Description = "Experience with CI/CD."
	jobs[2].Description = "Go, Docker and CI/CD for internal tools"
	jobs[5].IsActive = false
	jobs[6].Location = "Melbourne, Australia"
	p := keywordProfileFor(ResumeJobMatchInput{Position: "Senior Backend Engineer", Skills: []string{"Docker", "Go", "CI/CD"}})
	hits, err := p.rank(context.Background(), jobs, "Seattle", 100)
	require.NoError(t, err)
	require.Len(t, hits, 2)
	require.Equal(t, int64(3), hits[0].job.ID)
	require.Equal(t, int64(1), hits[1].job.ID)
	require.Greater(t, hits[0].score, hits[1].score)
	require.LessOrEqual(t, hits[0].score, 100.0)
	empty := keywordProfileFor(ResumeJobMatchInput{PreferredLocation: "Seattle", Experience: "[]", Skills: []string{"null", "{}"}})
	require.Empty(t, empty.searchTerms())
	hits, err = empty.rank(context.Background(), jobs, "Seattle", 100)
	require.NoError(t, err)
	require.Empty(t, hits)
}

func TestKeywordMatchingCancellationAndValidationBeforeProviders(t *testing.T) {
	t.Setenv("ENABLE_KEYWORD_JOB_MATCHING", "true")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// No database or providers are connected. Validation and cancellation
	// must occur before any lookup, embedding, or generation work begins.
	s := &jobMatcherService{embeddingSvc: &EmbeddingService{}}
	_, err := s.MatchAndStore(ctx, ResumeJobMatchInput{})
	require.ErrorIs(t, err, ErrInvalidUserID)
	_, err = s.MatchAndStore(ctx, ResumeJobMatchInput{UserID: 4})
	require.ErrorIs(t, err, ErrMissingResumeHash)
	_, err = s.MatchAndStore(ctx, ResumeJobMatchInput{UserID: 4, ResumeHash: "v1", Position: "Analyst"})
	require.ErrorIs(t, err, context.Canceled)
}
