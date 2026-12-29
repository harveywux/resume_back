package services

import (
	"context"
	"encoding/json"
	"html"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"resumeai/models"
	"resumeai/utils"
)

// MatchFieldValues accepts text and the arrays/objects saved by the resume
// editor. Never turn JSON keys, IDs or date metadata into skills.
func MatchFieldValues(raw string) []string {
	var values []string
	var walk func(any, int)
	walk = func(value any, depth int) {
		if depth > 8 || len(values) >= 256 {
			return
		}
		switch v := value.(type) {
		case string:
			v = strings.TrimSpace(v)
			if v == "" || v == "null" {
				return
			}
			if strings.ContainsRune("[{\"", rune(v[0])) {
				var nested any
				if json.Unmarshal([]byte(v), &nested) == nil {
					walk(nested, depth+1)
					return
				}
			}
			values = append(values, v)
		case []any:
			for _, item := range v {
				walk(item, depth+1)
			}
		case map[string]any:
			keys := make([]string, 0, len(v))
			for key := range v {
				switch strings.ToLower(key) {
				case "id", "email", "phone", "url", "location", "category", "level", "proficiency", "startdate", "enddate", "start_date", "end_date":
					continue
				}
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				walk(v[key], depth+1)
			}
		}
	}
	walk(raw, 0)
	return values
}

// Word boundaries are important for short names (Go, C#, SQL) and for
// distinguishing Java from JavaScript. Keep only close spelling variants.
var keywordAliases = map[string][]string{
	"golang": {"go"}, "javascript": {"js", "ecmascript"}, "typescript": {"ts"},
	"postgresql": {"postgres"}, "kubernetes": {"k8s"}, "aws": {"amazon web services"},
	"gcp": {"google cloud platform", "google cloud"}, "machine learning": {"ml"},
	"artificial intelligence": {"ai"}, "frontend": {"front end"}, "backend": {"back end"},
	"fullstack": {"full stack"}, "ci cd": {"cicd"}, "react": {"reactjs", "react js"},
	"nodejs": {"node js"}, "vue": {"vuejs", "vue js"}, "nextjs": {"next js"},
	"c#": {"csharp"}, "c++": {"cpp"}, "dotnet": {"aspnet"},
}

var keywordKnownSkills = func() []string {
	all := map[string]bool{}
	for k := range skillSynonyms {
		switch k {
		case "next", "express", "testing", "node", "csharp", "ci/cd":
			continue
		}
		all[k] = true
	}
	for k := range keywordAliases {
		all[k] = true
	}
	for _, k := range strings.Fields("sql linux excel tableau figma salesforce sap autocad revit seo sem accounting nursing analytics marketing recruiting payroll auditing logistics") {
		all[k] = true
	}
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}()

var matchSpelling = strings.NewReplacer("asp.net", "aspnet", ".net", "dotnet")
var goVerb = regexp.MustCompile(`\bgo[ -]+(to|beyond|above|through|the|into|forward|far|live|getter|out|after|further|where|from|back|on|over)\b`)

func keywordText(s string) string {
	if strings.Contains(s, "<") {
		s = htmlTagRe.ReplaceAllString(s, " ")
	}
	s = matchSpelling.Replace(strings.ToLower(html.UnescapeString(s)))
	if strings.Contains(s, "go") {
		s = goVerb.ReplaceAllString(s, "$1")
	}
	words := strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '+' && r != '#'
	})
	return " " + strings.Join(words, " ") + " "
}

func hasKeyword(text, term string) bool {
	if strings.Contains(text, " "+term+" ") {
		return true
	}
	for _, variant := range keywordAliases[term] {
		if strings.Contains(text, " "+variant+" ") {
			return true
		}
	}
	return false
}

type keywordProfile struct {
	role, skills, context []string
}

func (p keywordProfile) searchTerms() []string {
	terms := append([]string{}, p.role...)
	terms = append(terms, p.skills...)
	terms = append(terms, p.context...)
	for _, term := range p.skills {
		terms = append(terms, keywordAliases[term]...)
	}
	var search []string
	seen := map[string]bool{}
	for _, term := range terms {
		if term == "dotnet" {
			search = append(search, ".net")
		}
		// Partial SQL hits only select candidates. Validate whole phrases in Go.
		for _, part := range strings.Fields(term) {
			if !seen[part] && len(part) >= 2 {
				search = append(search, part)
				seen[part] = true
			}
			if len(search) >= 80 {
				return search
			}
		}
	}
	return search
}

func keywordProfileFor(input ResumeJobMatchInput) keywordProfile {
	var p keywordProfile
	role := keywordText(strings.Join(MatchFieldValues(input.Position), " "))
	seen := map[string]bool{}
	for _, word := range strings.Fields(role) {
		switch word {
		case "senior", "seniority", "junior", "sr", "jr", "lead", "staff", "principal", "level", "ii", "iii", "iv", "remote", "hybrid", "full", "time", "new", "grad", "entry", "and", "or", "the", "of", "for":
			continue
		}
		if len(word) >= 2 && len(word) <= 50 && !seen[word] && len(p.role) < 12 {
			p.role = append(p.role, word)
			seen[word] = true
		}
	}
	var source []string
	for _, text := range []string{input.Summary, input.Experience, input.Education, input.JobDescription} {
		source = append(source, MatchFieldValues(text)...)
	}
	prose := keywordText(strings.Join(source, " "))
	skills := map[string]bool{}
	for _, skill := range input.Skills {
		for _, value := range MatchFieldValues(skill) {
			for _, part := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(",;|\n•，、", r) }) {
				item := strings.TrimSpace(keywordText(part))
				if len(item) < 2 || len(item) > 64 || len(skills) >= 40 {
					continue
				}
				for canonical, aliases := range keywordAliases {
					for _, alias := range aliases {
						if alias == item {
							item = canonical
						}
					}
				}
				if _, stop := stopWords[item]; !stop {
					skills[item] = true
				}
			}
		}
	}
	for _, skill := range keywordKnownSkills {
		if hasKeyword(prose, skill) || hasKeyword(role, skill) {
			skills[skill] = true
		}
	}
	for skill := range skills {
		p.skills = append(p.skills, skill)
	}
	sort.Strings(p.skills)
	// Conservative fallback for occupations outside the built-in vocabulary.
	// A prose term counts only when it occurs in a posting's title.
	for _, word := range extractKeywords(prose, 60) {
		if len(word) < 5 || len(word) > 40 || skills[word] || seen[word] {
			continue
		}
		switch word {
		case "professional", "experienced", "senior", "engineer", "manager", "development", "years", "project", "projects", "business", "company", "customer", "products", "worked", "working", "managed", "built", "delivered", "developed", "designed", "solutions", "bachelor", "master", "university", "college", "tools", "communication", "people", "international", "remote", "seeking":
			continue
		}
		p.context = append(p.context, word)
		if len(p.context) == 12 {
			break
		}
	}
	return p
}

type keywordHit struct {
	job             *models.JobPosting
	score           float64
	reasons, skills []string
}

func (p keywordProfile) score(job *models.JobPosting, preferred string) keywordHit {
	title := keywordText(job.Title)
	body := keywordText(job.Department + " " + job.Description)
	var roles, skills, context []string
	for _, word := range p.role {
		if hasKeyword(title, word) {
			roles = append(roles, word)
		}
	}
	roleMatch := len(roles) > 0 && (len(roles) == len(p.role) || len(roles) >= 2)
	titleSkills := 0
	for _, skill := range p.skills {
		if hasKeyword(title, skill) {
			titleSkills++
		} else if !hasKeyword(body, skill) {
			continue
		}
		skills = append(skills, skill)
	}
	for _, term := range p.context {
		if hasKeyword(title, term) {
			context = append(context, term)
		}
	}
	if !roleMatch && len(skills) == 0 && len(context) == 0 {
		return keywordHit{}
	}
	var reasons []string
	score := 0.0
	if roleMatch {
		score += 35 + 10*float64(len(roles))/float64(len(p.role))
		reasons = append(reasons, "Job title matches your target role: "+job.Title)
	}
	if len(skills) > 0 {
		score += math.Min(40, 10+float64(len(skills))*6+float64(titleSkills)*6)
		reasons = append(reasons, "Shared keywords: "+strings.Join(skills[:min(6, len(skills))], ", "))
	}
	if len(context) > 0 {
		score += math.Min(12, float64(len(context))*6)
		reasons = append(reasons, "Resume terms in the title: "+strings.Join(context[:min(4, len(context))], ", "))
	}
	score += computeLocationBoost(job.Location, job.RemoteType, preferred) + computeRecencyBoost(job)
	return keywordHit{job: job, score: math.Min(100, math.Round(score*100)/100), reasons: reasons, skills: skills}
}

func (p keywordProfile) rank(ctx context.Context, jobs []*models.JobPosting, preferred string, limit int) ([]keywordHit, error) {
	var hits []keywordHit
	for _, job := range jobs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if job == nil || !job.IsActive || job.ClosedAt != nil || !utils.IsSupportedJobLocation(job.Location, job.RemoteType) || models.MatchIsIntern(job.Title, job.Description) {
			continue
		}
		if hit := p.score(job, preferred); hit.score > 0 {
			hits = append(hits, hit)
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].job.ID > hits[j].job.ID
	})
	seenIDs := map[int64]bool{}
	seenURLs := map[string]bool{}
	counts := map[int]int{}
	unique := hits[:0]
	for _, hit := range hits {
		job := hit.job
		url := strings.TrimRight(strings.TrimSpace(job.JobURL), "/")
		if seenIDs[job.ID] || (url != "" && seenURLs[url]) || counts[job.CompanyID] >= 3 {
			continue
		}
		seenIDs[job.ID], seenURLs[url] = true, true
		counts[job.CompanyID]++
		unique = append(unique, hit)
		if len(unique) >= limit {
			break
		}
	}
	return unique, nil
}

func (s *jobMatcherService) matchKeywords(ctx context.Context, input ResumeJobMatchInput) ([]*models.ResumeJobMatchRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	started := time.Now()
	p := keywordProfileFor(input)
	limit := input.MaxResults
	if limit <= 0 || limit > defaultMaxResults {
		limit = defaultMaxResults
	}
	candidates := input.CandidateJobLimit
	if candidates <= 0 || candidates > 1000 {
		candidates = 1000
	}
	var jobs []*models.JobPosting
	if terms := p.searchTerms(); len(terms) > 0 {
		var err error
		jobs, err = s.postings.ListKeywordCandidates(ctx, input.UserID, terms, candidates)
		if err != nil {
			return nil, err
		}
	}
	hits, err := p.rank(ctx, jobs, input.PreferredLocation, limit)
	if err != nil {
		return nil, err
	}
	creates := make([]models.JobMatchCreate, 0, len(hits))
	skills := make(map[int64][]string, len(hits))
	for _, hit := range hits {
		creates = append(creates, models.JobMatchCreate{JobPostingID: hit.job.ID, MatchScore: hit.score, FitReasons: hit.reasons})
		skills[hit.job.ID] = hit.skills
	}
	if err := s.matches.SaveKeywordMatches(ctx, input.UserID, input.ResumeHash, started, creates); err != nil {
		return nil, err
	}
	results, err := s.matches.ListByUserAndResume(input.UserID, input.ResumeHash, limit)
	if err != nil {
		return nil, err
	}
	for _, result := range results {
		result.MatchedSkills = skills[result.JobPostingID]
	}
	return results, nil
}
