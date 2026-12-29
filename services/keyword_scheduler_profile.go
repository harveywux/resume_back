package services

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"resumeai/models"
)

// Only job-related preference fields are used. Contact details, EEO information,
// marketing flags, and a person's name are never treated as job keywords.
func keywordMatchInput(item *models.ResumeWithUser, experiences []models.ExperienceRecord) ResumeJobMatchInput {
	resume := item.Resume
	var preferences map[string]json.RawMessage
	_ = json.Unmarshal(item.JobPreferences, &preferences)
	preference := func(keys ...string) string {
		for _, key := range keys {
			if value := keywordProfileText(preferences[key]); value != "" {
				return value
			}
		}
		return ""
	}
	position := preference("target_role", "targetRole", "desired_job_title", "job_title", "jobTitle", "position", "desired_roles", "target_roles")
	if position == "" {
		position = deriveMatchPosition("", experiences)
	}
	summary := keywordProfileText(resume.Summary)
	if summary == "" {
		summary = preference("summary", "professional_summary")
	}
	experience := keywordProfileText(json.RawMessage(resume.Experience))
	if len(experiences) > 0 {
		experience = summariseExperiences(experiences)
	}
	if experience == "" {
		experience = preference("experience", "experiences")
	}
	education := keywordProfileText(json.RawMessage(resume.Education))
	if education == "" {
		education = preference("education")
	}
	if education == "" {
		education = strings.TrimSpace(strings.Join([]string{preference("most_recent_degree"), preference("major")}, " "))
	}
	skills := parseSkills(resume.Skills)
	if len(skills) == 0 {
		skills = parseSkills(preferences["skills"])
	}
	if len(skills) == 0 && strings.TrimSpace(resume.SkillsCategorized) != "" {
		skills = []string{resume.SkillsCategorized}
	}
	location := preference("preferred_locations", "preferredLocation", "preferred_location")
	if location == "" {
		location = strings.TrimSpace(resume.Location)
	}
	jobDescription := keywordProfileText(json.RawMessage(resume.JobDescription))
	if jobDescription == "" {
		jobDescription = preference("job_description", "jobDescription")
	}
	years, _ := strconv.ParseFloat(preference("years_of_experience"), 64)
	if years > 0 && years < 100 {
		experience = strings.TrimSpace(experience + fmt.Sprintf("\n%g years of experience", years))
	} else {
		years = 0
	}
	input := ResumeJobMatchInput{
		UserID: resume.UserID, Position: position, Summary: summary, Experience: experience,
		Education: education, JobDescription: jobDescription, PreferredLocation: location,
		Skills: skills, CandidateYOE: years, CandidateJobLimit: 1000, MaxResults: 100,
		QuickMode: true,
	}
	input.ResumeHash = DeriveResumeHash(ResumeHashInput{
		Position: input.Position, Summary: input.Summary, Experience: input.Experience,
		Education: input.Education, JobDescription: input.JobDescription,
		Location: input.PreferredLocation, Skills: input.Skills,
	})
	return input
}

func keywordProfileText(raw json.RawMessage) string {
	text := strings.TrimSpace(string(raw))
	switch text {
	case "", "null", "{}", "[]":
		return ""
	}
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return strings.TrimSpace(value)
	}
	return text
}
