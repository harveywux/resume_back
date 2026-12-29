package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	_ "github.com/lib/pq"

	"resumeai/config"
	"resumeai/models"
	"resumeai/utils"
)

// RunJobTask uses libpq's PG* settings. On the VM both workers use peer
// authentication over a Unix socket. Neither needs the web app's secrets.
func RunJobTask(task string) error {
	if os.Getenv("PGDATABASE") == "" || os.Getenv("PGHOST") == "" || os.Getenv("PGUSER") == "" {
		return errors.New("set PGDATABASE, PGHOST and PGUSER for scheduled job tasks")
	}
	if config.LocalOffline() && task == "sync-public-jobs" {
		return errors.New("network sync is disabled in offline mode")
	}
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		return err
	}
	time.Local = loc
	db, err := sql.Open("postgres", "TimeZone=America/Los_Angeles connect_timeout=10")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(5)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		return err
	}
	switch task {
	case "sync-public-jobs":
		return syncPublicJobs(ctx, db)
	case "refresh-job-matches":
		if !config.KeywordJobMatchingEnabled() {
			return errors.New("keyword matching is not enabled")
		}
		logger := utils.NewLogger()
		matcher := NewJobMatcherService(models.NewJobPostingModel(db), models.NewResumeJobMatchModel(db), logger, nil, nil, ctx)
		scheduler := NewKeywordJobScheduler(models.NewResumeModel(db), matcher, logger)
		result, matchErr := scheduler.RunOnce(ctx)
		log.Printf("keyword refresh: %+v", result)
		purgeErr := pruneClosedJobs(ctx, db)
		return errors.Join(matchErr, purgeErr)
	default:
		return errors.New("unrecognized job task")
	}
}

// The public sync worker never follows links in postings or arbitrary careers
// URLs. Only the two public HTTPS list APIs can be queried.
var greenhouseList = regexp.MustCompile(`^/v1/boards/[a-zA-Z0-9_-]+/jobs$`)
var leverList = regexp.MustCompile(`^/v0/postings/[a-zA-Z0-9_-]+$`)

type publicBoardTransport struct{ base http.RoundTripper }

func (t publicBoardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if r.Method != http.MethodGet || u.Scheme != "https" || u.User != nil ||
		!((u.Host == "boards-api.greenhouse.io" && greenhouseList.MatchString(u.EscapedPath())) ||
			(u.Host == "api.lever.co" && leverList.MatchString(u.EscapedPath()))) {
		return nil, errors.New("not a public job board list request")
	}
	r = r.Clone(r.Context())
	r.Header.Set("User-Agent", "HiHiredJobSync/1.0")
	resp, err := t.base.RoundTrip(r)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("public board returned status %d", resp.StatusCode)
	}
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, 32<<20), resp.Body}
	return resp, nil
}

// Reject incomplete inventories before SyncCompany can close existing jobs.
type checkedPublicBoard struct{ ATSProvider }

func (b checkedPublicBoard) FetchJobs(ctx context.Context, c *models.JobCompany) ([]*models.JobPosting, error) {
	jobs, err := b.ATSProvider.FetchJobs(ctx, c)
	if err != nil {
		return nil, err
	}
	if len(jobs) == 0 || len(jobs) == 500 {
		return nil, fmt.Errorf("public board returned an empty or potentially truncated inventory (%d)", len(jobs))
	}
	for _, job := range jobs {
		if job == nil || job.ExternalJobID == "" || job.JobURL == "" {
			return nil, errors.New("incomplete public posting")
		}
		for _, raw := range []string{job.JobURL, job.ApplicationURL} {
			if raw == "" {
				continue
			}
			u, err := url.Parse(raw)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
				return nil, errors.New("invalid public posting link")
			}
		}
	}
	return jobs, nil
}

func syncPublicJobs(ctx context.Context, db *sql.DB) error {
	logger := utils.NewLogger()
	svc := NewJobIngestionService(db, logger, nil, ctx, ClassifyThrottleConfig{})
	svc.PauseClassifier()
	svc.publicBoardsOnly = true
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Timeout: 45 * time.Second, Transport: publicBoardTransport{transport}}
	svc.providers = map[string]ATSProvider{
		"greenhouse": checkedPublicBoard{NewGreenhouseProvider(client, logger)},
		"lever":      checkedPublicBoard{NewLeverProvider(client, logger)},
	}
	companies, err := svc.companyModel.ListActive()
	if err != nil {
		return err
	}
	var succeeded, failed, found int
	for _, company := range companies {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, ok := svc.providers[strings.ToLower(strings.TrimSpace(company.ATSProvider))]; !ok {
			continue
		}
		result, err := svc.SyncCompany(ctx, company.ID)
		if err != nil {
			log.Printf("public sync company %d: %v", company.ID, err)
			failed++
			continue
		}
		found += result.JobsFound
		succeeded++
	}
	log.Printf("public sync: succeeded=%d failed=%d found=%d", succeeded, failed, found)
	if failed > 0 || succeeded == 0 {
		return fmt.Errorf("public sync needs attention: %d succeeded, %d failed", succeeded, failed)
	}
	return nil
}

// Retain closed jobs for two months and preserve references kept by users.
func pruneClosedJobs(ctx context.Context, db *sql.DB) error {
	var total int64
	for {
		result, err := db.ExecContext(ctx, `
			DELETE FROM job_postings WHERE id IN (
				SELECT p.id FROM job_postings p
				WHERE NOT p.is_active AND p.closed_at < CURRENT_TIMESTAMP - INTERVAL '2 months'
				  AND NOT EXISTS (SELECT 1 FROM job_applications a WHERE a.job_posting_id=p.id)
				  AND NOT EXISTS (SELECT 1 FROM dismissed_job_matches d WHERE d.job_posting_id=p.id)
				  AND NOT EXISTS (SELECT 1 FROM resume_job_matches m JOIN job_applications a
				     ON a.resume_job_match_id=m.id WHERE m.job_posting_id=p.id)
				ORDER BY p.id LIMIT 500 FOR UPDATE OF p SKIP LOCKED
			) AND NOT is_active`)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		total += n
		if n < 500 {
			log.Printf("closed job cleanup: removed=%d", total)
			return nil
		}
	}
}
