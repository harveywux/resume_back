package services

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"resumeai/models"
)

type testBoardTransport func(*http.Request) (*http.Response, error)

func (f testBoardTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPublicBoardTransport(t *testing.T) {
	const gh = "https://boards-api.greenhouse.io/v1/boards/example/jobs?content=true"
	const lever = "https://api.lever.co/v0/postings/example?mode=json"
	for _, tc := range []struct {
		url, method string
		status      int
		allowed     bool
	}{
		{gh, "GET", 200, true},
		{lever, "GET", 200, true},
		{gh, "POST", 200, false},
		{"http://api.lever.co/v0/postings/example", "GET", 200, false},
		{"https://api.lever.co.example.org/v0/postings/example", "GET", 200, false},
		{"https://name@api.lever.co/v0/postings/example", "GET", 200, false},
		{"https://api.lever.co/v0/postings/test%2Fanything", "GET", 200, false},
		{"https://boards-api.greenhouse.io/v1/boards/example/jobs/42", "GET", 200, false},
		{gh, "GET", 302, false},
		{lever, "GET", 429, false},
	} {
		called := false
		tr := publicBoardTransport{testBoardTransport(func(req *http.Request) (*http.Response, error) {
			called = true
			return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader("[]"))}, nil
		})}
		req, err := http.NewRequest(tc.method, tc.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.RoundTrip(req)
		if resp != nil {
			resp.Body.Close()
		}
		if (err == nil) != tc.allowed || (tc.status == 200 && !tc.allowed && called) {
			t.Errorf("%s %s status=%d called=%v err=%v", tc.method, tc.url, tc.status, called, err)
		}
	}
}

type testPublicInventory []*models.JobPosting

func (jobs testPublicInventory) FetchJobs(context.Context, *models.JobCompany) ([]*models.JobPosting, error) {
	return jobs, nil
}

func TestCheckedPublicInventory(t *testing.T) {
	valid := &models.JobPosting{ExternalJobID: "42", JobURL: "https://jobs.example.org/42"}
	capped := make(testPublicInventory, 500)
	for i := range capped {
		capped[i] = valid
	}
	for _, jobs := range []testPublicInventory{
		nil, {nil}, capped, {{}}, {valid, {ExternalJobID: "43", JobURL: "javascript:void(0)"}},
		{{ExternalJobID: "44", JobURL: valid.JobURL, ApplicationURL: "http://example.org/apply"}},
	} {
		if _, err := (checkedPublicBoard{jobs}).FetchJobs(context.Background(), nil); err == nil {
			t.Error("accepted an incomplete or unsafe inventory")
		}
	}
	if _, err := (checkedPublicBoard{testPublicInventory{valid}}).FetchJobs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
}
