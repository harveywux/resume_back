package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"resumeai/models"
)

type keywordTestProfiles struct {
	mu          sync.Mutex
	ids         []int
	items       map[int]*models.ResumeWithUser
	experiences map[int][]models.ExperienceRecord
	listError   error
}

func (p *keywordTestProfiles) ListKeywordMatchingUserIDs(context.Context) ([]int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int(nil), p.ids...), p.listError
}
func (p *keywordTestProfiles) GetKeywordMatchingProfile(_ context.Context, id int) (*models.ResumeWithUser, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	item := p.items[id]
	if item == nil {
		return nil, sql.ErrNoRows
	}
	copy := *item
	return &copy, nil
}
func (p *keywordTestProfiles) GetExperiencesByResumeIDContext(_ context.Context, id int) ([]models.ExperienceRecord, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]models.ExperienceRecord(nil), p.experiences[id]...), nil
}
func (p *keywordTestProfiles) set(id int, summary string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	encoded, _ := json.Marshal(summary)
	p.items[id] = &models.ResumeWithUser{Resume: models.Resume{UserID: id, Summary: encoded}}
}

type keywordTestMatcher struct {
	mu     sync.Mutex
	inputs []ResumeJobMatchInput
	call   func(context.Context, ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error)
}

func (m *keywordTestMatcher) MatchAndStore(ctx context.Context, input ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
	m.mu.Lock()
	m.inputs = append(m.inputs, input)
	m.mu.Unlock()
	if m.call != nil {
		return m.call(ctx, input)
	}
	return []*models.ResumeJobMatchRecord{{}}, nil
}
func (m *keywordTestMatcher) snapshot() []ResumeJobMatchInput {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]ResumeJobMatchInput(nil), m.inputs...)
}
func keywordWait(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("keyword worker did not finish")
		}
		time.Sleep(time.Millisecond)
	}
}
func keywordFixture() (*keywordTestProfiles, *keywordTestMatcher, *KeywordJobScheduler) {
	profiles := &keywordTestProfiles{ids: []int{1}, items: map[int]*models.ResumeWithUser{}}
	profiles.set(1, "Go software engineer")
	matcher := &keywordTestMatcher{}
	s := newKeywordJobScheduler(profiles, matcher, nil)
	s.debounce = 15 * time.Millisecond
	s.pollInterval = 2 * time.Millisecond
	return profiles, matcher, s
}

func TestKeywordSchedulerRunOnceDoesNotRequireEmailAndClearsEmptyProfiles(t *testing.T) {
	p, m, s := keywordFixture()
	p.ids = []int{1, 2, 1, 3}
	p.set(2, "")
	p.items[1].EmailUnsubscribed = true
	p.items[1].MarketingOptIn = false
	result, err := s.RunOnce(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if result.UsersConsidered != 3 || result.Processed != 2 || result.Skipped != 1 || result.MatchesFound != 2 {
		t.Fatalf("unexpected result: %+v", result)
	}
	inputs := m.snapshot()
	if len(inputs) != 2 {
		t.Fatalf("calls=%d", len(inputs))
	}
	for _, input := range inputs {
		if !input.QuickMode || input.ResumeHash == "" {
			t.Fatalf("not keyword-only: %+v", input)
		}
	}
	if inputs[1].Summary != "" || inputs[1].Position != "" {
		t.Fatalf("empty profile gained search terms: %+v", inputs[1])
	}
	if s.Pending(1) || s.Pending(2) {
		t.Fatal("completed run remained pending")
	}
	if _, err := s.RunOnce(t.Context()); err != nil || len(m.snapshot()) != 4 {
		t.Fatal("daily run must refresh even unchanged profiles")
	}
}

func TestKeywordSchedulerCoalescesAutosavesAndRefreshesLatestData(t *testing.T) {
	p, m, s := keywordFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.Start(ctx, 0)
	for range 50 {
		s.QueueUser(1)
	}
	p.set(1, "Updated Go engineer")
	if !s.Pending(1) {
		t.Fatal("queued save must be observable")
	}
	keywordWait(t, func() bool { return len(m.snapshot()) == 1 && !s.Pending(1) })
	if got := m.snapshot()[0].Summary; got != "Updated Go engineer" {
		t.Fatalf("used stale profile: %q", got)
	}
	for range 20 {
		s.QueueUser(1)
	}
	keywordWait(t, func() bool { return !s.Pending(1) })
	if len(m.snapshot()) != 1 {
		t.Fatal("identical rapid saves repeated matching")
	}
}

func TestKeywordSchedulerSaveDuringMatchIsNotLost(t *testing.T) {
	p, m, s := keywordFixture()
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	m.call = func(ctx context.Context, input ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
		if input.Summary == "Go software engineer" {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.Start(ctx, 0)
	s.QueueUser(1)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("matching did not start")
	}
	p.set(1, "New data engineering profile")
	for range 30 {
		s.QueueUser(1)
	}
	if !s.Pending(1) {
		t.Fatal("active matching must be pending")
	}
	close(release)
	keywordWait(t, func() bool { return len(m.snapshot()) == 2 && !s.Pending(1) })
	if m.snapshot()[1].Summary != "New data engineering profile" {
		t.Fatal("new profile was lost during active match")
	}
}

func TestKeywordSchedulerFullRunsAreCoalescedAndWaitForInitialSync(t *testing.T) {
	_, m, s := keywordFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.Start(ctx, 0)
	time.Sleep(25 * time.Millisecond)
	if len(m.snapshot()) != 0 {
		t.Fatal("worker must not match before first sync/explicit trigger")
	}
	if !s.TriggerAll() || s.TriggerAll() {
		t.Fatal("full run requests were not coalesced")
	}
	keywordWait(t, func() bool { return len(m.snapshot()) == 1 && !s.Pending(1) })
}

func TestKeywordSchedulerRejectsOverlappingRunOnce(t *testing.T) {
	_, m, s := keywordFixture()
	started := make(chan struct{})
	release := make(chan struct{})
	m.call = func(ctx context.Context, _ ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
		close(started)
		select {
		case <-release:
			return nil, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	done := make(chan error, 1)
	go func() { _, err := s.RunOnce(t.Context()); done <- err }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not start")
	}
	if _, err := s.RunOnce(t.Context()); !errors.Is(err, ErrKeywordMatchingRunning) {
		t.Fatalf("overlap error=%v", err)
	}
	if s.TriggerAll() || !s.Pending(1) {
		t.Fatal("active full run must coalesce triggers and report pending")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestKeywordSchedulerErrorsAndCancellation(t *testing.T) {
	p, m, s := keywordFixture()
	p.ids = []int{1, 2}
	p.set(2, "Python engineer")
	m.call = func(_ context.Context, input ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
		if input.UserID == 1 {
			return nil, errors.New("fixture failure")
		}
		return nil, nil
	}
	result, err := s.RunOnce(t.Context())
	if err == nil || result.Errors != 1 || result.Processed != 1 || s.Pending(1) {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.RunOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation=%v", err)
	}
	if _, err := NewKeywordJobScheduler(nil, m, nil).RunOnce(t.Context()); err == nil {
		t.Fatal("nil model should fail without panic")
	}
}

func TestKeywordSchedulerPositiveIntervalRunsPeriodically(t *testing.T) {
	_, m, s := keywordFixture()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.Start(ctx, 15*time.Millisecond)
	keywordWait(t, func() bool { return len(m.snapshot()) > 0 })
	cancel()
	keywordWait(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return s.stopped })
	s.QueueUser(1)
	if s.Pending(1) {
		t.Fatal("stopped scheduler accepted refresh")
	}
}

func TestKeywordSchedulerProfileInputsExcludeIdentityAndRespectPreferences(t *testing.T) {
	item := &models.ResumeWithUser{
		Resume:         models.Resume{UserID: 7, Name: "Personal Name", Email: "person@example.com", Summary: json.RawMessage(`null`), Skills: json.RawMessage(`[]`), Location: "Old location", Education: "[]"},
		JobPreferences: json.RawMessage(`{"target_role":"Data Engineer","skills":["SQL","Go"],"preferred_locations":"Seattle","years_of_experience":4,"major":"Computer Science","gender":"private-gender","email":"private@example.com"}`),
	}
	input := keywordMatchInput(item, []models.ExperienceRecord{{JobTitle: "Backend Engineer", Description: "Built APIs"}})
	if input.Position != "Data Engineer" || input.PreferredLocation != "Seattle" || input.CandidateYOE != 4 || len(input.Skills) != 2 || input.Education != "Computer Science" {
		t.Fatalf("input=%+v", input)
	}
	encoded, _ := json.Marshal(input)
	for _, private := range []string{"Personal Name", "private-gender", "person@example.com", "private@example.com"} {
		if strings.Contains(string(encoded), private) {
			t.Fatalf("identity used as keyword: %s", private)
		}
	}
	firstHash := input.ResumeHash
	item.JobPreferences = json.RawMessage(`{"target_role":"Data Engineer","skills":["SQL","Go"],"preferred_locations":"Boston","years_of_experience":4,"major":"Computer Science"}`)
	if keywordMatchInput(item, nil).ResumeHash == firstHash {
		t.Fatal("location change must invalidate match snapshot")
	}
	item.JobPreferences = nil
	if input = keywordMatchInput(item, nil); input.Position != "" || input.Summary != "" || input.Education != "" {
		t.Fatalf("empty metadata became job keywords: %+v", input)
	}
}
