package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"resumeai/models"
	"resumeai/utils"
)

const DefaultKeywordJobMatchInterval = 24 * time.Hour

var ErrKeywordMatchingRunning = errors.New("keyword job matching is already running")

type keywordProfileStore interface {
	ListKeywordMatchingUserIDs(context.Context) ([]int, error)
	GetKeywordMatchingProfile(context.Context, int) (*models.ResumeWithUser, error)
	GetExperiencesByResumeIDContext(context.Context, int) ([]models.ExperienceRecord, error)
}

type KeywordJobRunResult struct {
	UsersConsidered int `json:"users_considered"`
	Processed       int `json:"processed"`
	Skipped         int `json:"skipped"`
	MatchesFound    int `json:"matches_found"`
	Errors          int `json:"errors"`
}

type keywordPendingUser struct{ first, due time.Time }
type keywordCompletedUser struct {
	hash string
	at   time.Time
}

// KeywordJobScheduler stores keyword matches only. It has no mail or AI dependency.
// QueueUser is suitable for ResumeModel.SetProfileSavedHook: it does no DB work.
type KeywordJobScheduler struct {
	profiles keywordProfileStore
	matcher  ResumeJobMatcher
	logger   *utils.Logger

	startOnce                            sync.Once
	runMu                                sync.Mutex
	mu                                   sync.Mutex
	pending                              map[int]keywordPendingUser
	completed                            map[int]keywordCompletedUser
	allPending, allRunning, stopped      bool
	activeUser                           int
	wake                                 chan struct{}
	debounce, pollInterval, dedupeWindow time.Duration
}

func NewKeywordJobScheduler(resumes *models.ResumeModel, matcher ResumeJobMatcher, logger *utils.Logger) *KeywordJobScheduler {
	if resumes == nil {
		return newKeywordJobScheduler(nil, matcher, logger)
	}
	return newKeywordJobScheduler(resumes, matcher, logger)
}

func newKeywordJobScheduler(profiles keywordProfileStore, matcher ResumeJobMatcher, logger *utils.Logger) *KeywordJobScheduler {
	if logger == nil {
		logger = utils.NewLogger()
	}
	return &KeywordJobScheduler{
		profiles: profiles, matcher: matcher, logger: logger,
		pending: make(map[int]keywordPendingUser), completed: make(map[int]keywordCompletedUser),
		wake: make(chan struct{}, 1), debounce: 2 * time.Second,
		pollInterval: 250 * time.Millisecond, dedupeWindow: 30 * time.Second,
	}
}

// Start starts one save-trigger worker. Zero disables the periodic timer; callers
// can use a systemd daily timer with RunOnce instead. A positive interval enables
// periodic refreshes. Startup does not run against an as-yet-empty jobs database:
// call TriggerAll after the initial job sync has completed.
func (s *KeywordJobScheduler) Start(ctx context.Context, interval time.Duration) {
	if s == nil || s.profiles == nil || s.matcher == nil || ctx.Err() != nil {
		return
	}
	s.startOnce.Do(func() { go s.loop(ctx, interval) })
}

func (s *KeywordJobScheduler) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// QueueUser coalesces autosaves and fetches the latest committed data at execution.
// Requests received during matching remain queued for a follow-up refresh.
func (s *KeywordJobScheduler) QueueUser(userID int) {
	if s == nil || s.profiles == nil || s.matcher == nil || userID <= 0 {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	entry, exists := s.pending[userID]
	if !exists {
		entry.first = now
	}
	entry.due = now.Add(s.debounce)
	if latest := entry.first.Add(10 * time.Second); entry.due.After(latest) {
		entry.due = latest
	}
	s.pending[userID] = entry
	s.mu.Unlock()
	s.signal()
}

// TriggerAll queues at most one full run, without SMTP or a request-scoped context.
func (s *KeywordJobScheduler) TriggerAll() bool {
	if s == nil || s.profiles == nil || s.matcher == nil {
		return false
	}
	s.mu.Lock()
	if s.stopped || s.allPending || s.allRunning {
		s.mu.Unlock()
		return false
	}
	s.allPending = true
	s.mu.Unlock()
	s.signal()
	return true
}

// Pending includes both queued and active refreshes, for client freshness status.
func (s *KeywordJobScheduler) Pending(userID int) bool {
	if s == nil || userID <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, queued := s.pending[userID]
	return queued || s.activeUser == userID || s.allPending || s.allRunning
}

func (s *KeywordJobScheduler) loop(ctx context.Context, interval time.Duration) {
	poll := time.NewTicker(s.pollInterval)
	defer poll.Stop()
	var periodic <-chan time.Time
	if interval > 0 {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		periodic = ticker.C
	}
	defer func() {
		s.mu.Lock()
		s.stopped = true
		s.pending = make(map[int]keywordPendingUser)
		s.allPending = false
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-periodic:
			s.TriggerAll()
		case <-s.wake:
		case <-poll.C:
		}
		if ctx.Err() != nil {
			return
		}
		s.work(ctx)
	}
}

func (s *KeywordJobScheduler) work(ctx context.Context) {
	if !s.runMu.TryLock() {
		return
	}
	defer s.runMu.Unlock()
	s.mu.Lock()
	all := s.allPending
	userID := 0
	if all {
		s.allPending = false
		s.allRunning = true
	} else {
		now := time.Now()
		for id, entry := range s.pending {
			if !entry.due.After(now) && (userID == 0 || id < userID) {
				userID = id
			}
		}
	}
	s.mu.Unlock()
	if all {
		defer s.finishAll()
		result, err := s.runAll(ctx)
		s.logRun(result, err)
	} else if userID > 0 {
		_, _, err := s.processUser(ctx, userID, false)
		if err != nil && ctx.Err() == nil {
			s.logger.Warn("keyword profile matching failed", map[string]interface{}{"user_id": userID, "error": err.Error()})
		}
	}
}

// RunOnce synchronously refreshes every user's matches, including cleared profiles.
// Concurrent full runs are rejected instead of repeating the same work.
func (s *KeywordJobScheduler) RunOnce(ctx context.Context) (KeywordJobRunResult, error) {
	if s == nil || s.profiles == nil || s.matcher == nil {
		return KeywordJobRunResult{}, errors.New("keyword matching is not configured")
	}
	if err := ctx.Err(); err != nil {
		return KeywordJobRunResult{}, err
	}
	if !s.runMu.TryLock() {
		return KeywordJobRunResult{}, ErrKeywordMatchingRunning
	}
	defer s.runMu.Unlock()
	s.mu.Lock()
	s.allPending = false
	s.allRunning = true
	s.mu.Unlock()
	defer s.finishAll()
	return s.runAll(ctx)
}

func (s *KeywordJobScheduler) finishAll() {
	s.mu.Lock()
	s.allRunning = false
	s.mu.Unlock()
	s.signal()
}

func (s *KeywordJobScheduler) runAll(ctx context.Context) (KeywordJobRunResult, error) {
	result := KeywordJobRunResult{}
	listCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	ids, err := s.profiles.ListKeywordMatchingUserIDs(listCtx)
	cancel()
	if err != nil {
		return result, err
	}
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		result.UsersConsidered++
		count, skipped, err := s.processUser(ctx, id, true)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err != nil {
			result.Errors++
			s.logger.Warn("keyword daily matching failed", map[string]interface{}{"user_id": id, "error": err.Error()})
		} else if skipped {
			result.Skipped++
		} else {
			result.Processed++
			result.MatchesFound += count
		}
	}
	if result.Errors > 0 {
		return result, fmt.Errorf("keyword matching failed for %d users", result.Errors)
	}
	return result, nil
}

func (s *KeywordJobScheduler) processUser(ctx context.Context, userID int, force bool) (int, bool, error) {
	s.mu.Lock()
	delete(s.pending, userID)
	s.activeUser = userID
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.activeUser = 0; s.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	item, err := s.profiles.GetKeywordMatchingProfile(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	if item == nil || item.Resume.UserID != userID {
		return 0, false, errors.New("invalid keyword matching profile")
	}
	var experiences []models.ExperienceRecord
	if item.Resume.ID > 0 {
		experiences, err = s.profiles.GetExperiencesByResumeIDContext(ctx, item.Resume.ID)
		if err != nil {
			return 0, false, err
		}
	}
	input := keywordMatchInput(item, experiences)
	s.mu.Lock()
	previous := s.completed[userID]
	duplicate := !force && previous.hash == input.ResumeHash && time.Since(previous.at) < s.dedupeWindow
	s.mu.Unlock()
	if duplicate {
		return 0, true, nil
	}
	// Even empty profiles reach the matcher so it can atomically replace old results
	// with an empty current snapshot, rather than exposing stale recommendations.
	matches, err := s.matcher.MatchAndStore(ctx, input)
	if err != nil {
		return 0, false, err
	}
	s.mu.Lock()
	s.completed[userID] = keywordCompletedUser{hash: input.ResumeHash, at: time.Now()}
	s.mu.Unlock()
	return len(matches), false, nil
}

func (s *KeywordJobScheduler) logRun(result KeywordJobRunResult, err error) {
	if err != nil {
		s.logger.Warn("keyword matching run failed", map[string]interface{}{"error": err.Error(), "result": result})
		return
	}
	s.logger.Info("keyword matching run completed", result)
}
