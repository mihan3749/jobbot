package model

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type Criteria struct {
	Position              string   `json:"position"`
	PositionTerms         []string `json:"position_terms"`
	Skills                []string `json:"skills"`
	ExperienceYears       *float64 `json:"experience_years"`
	SalaryMin             *int64   `json:"salary_min"`
	Currency              string   `json:"currency"`
	Cities                []string `json:"cities"`
	WorkFormats           []string `json:"work_formats"`
	ExcludedRequirements  []string `json:"excluded_requirements"`
	AdditionalPreferences []string `json:"additional_preferences"`
}

func (c *Criteria) Validate() error {
	c.Position = strings.TrimSpace(c.Position)
	c.Currency = strings.ToUpper(strings.TrimSpace(c.Currency))
	if c.Currency == "RUR" {
		c.Currency = "RUB"
	}
	c.PositionTerms = normalizeList(c.PositionTerms)
	c.Skills = normalizeList(c.Skills)
	c.Cities = normalizeList(c.Cities)
	c.WorkFormats = normalizeList(c.WorkFormats)
	c.ExcludedRequirements = normalizeList(c.ExcludedRequirements)
	c.AdditionalPreferences = normalizeList(c.AdditionalPreferences)
	if !validText(c.Position, 200) || (c.Currency != "" && !validCurrency(c.Currency)) ||
		(c.ExperienceYears != nil && (*c.ExperienceYears < 0 || *c.ExperienceYears > 80)) ||
		(c.SalaryMin != nil && (*c.SalaryMin < 0 || *c.SalaryMin > 1_000_000_000)) {
		return errors.New("invalid criteria values")
	}
	for _, values := range [][]string{c.PositionTerms, c.Skills, c.Cities, c.WorkFormats, c.ExcludedRequirements, c.AdditionalPreferences} {
		if !validList(values, 25, 250) {
			return errors.New("invalid criteria list")
		}
	}
	for _, format := range c.WorkFormats {
		if !slices.Contains([]string{"remote", "onsite", "hybrid"}, format) {
			return errors.New("invalid work format")
		}
	}
	if c.Position == "" {
		c.PositionTerms = nil
	}
	if c.Position != "" && len(c.PositionTerms) == 0 {
		c.PositionTerms = []string{c.Position}
	}
	if c.Position == "" && len(c.Skills)+len(c.Cities)+len(c.WorkFormats)+len(c.ExcludedRequirements)+len(c.AdditionalPreferences) == 0 &&
		c.ExperienceYears == nil && c.SalaryMin == nil {
		return errors.New("no usable criteria")
	}
	return nil
}

type Resume struct {
	Position        string   `json:"position"`
	ExperienceYears *float64 `json:"experience_years"`
	Experience      []string `json:"experience"`
	Skills          []string `json:"skills"`
	Education       []string `json:"education"`
	Languages       []string `json:"languages"`
	Technologies    []string `json:"technologies"`
	Additional      []string `json:"additional"`
}

func (r *Resume) Validate() error {
	r.Position = strings.TrimSpace(r.Position)
	if !validText(r.Position, 200) || (r.ExperienceYears != nil && (*r.ExperienceYears < 0 || *r.ExperienceYears > 80)) {
		return errors.New("invalid resume values")
	}
	count := 0
	for _, values := range []*[]string{&r.Experience, &r.Skills, &r.Education, &r.Languages, &r.Technologies, &r.Additional} {
		*values = normalizeList(*values)
		if !validList(*values, 30, 400) {
			return errors.New("invalid resume list")
		}
		count += len(*values)
	}
	if r.Position == "" && r.ExperienceYears == nil && count == 0 {
		return errors.New("no usable resume information")
	}
	return nil
}

type Profile struct {
	UserID       int64
	Query        string
	Criteria     *Criteria
	Resume       *Resume
	ResumeHash   string
	Revision     int64
	SubscribedAt *time.Time
}

type Vacancy struct {
	ID              int64    `json:"id"`
	Title           string   `json:"title"`
	Company         *string  `json:"company"`
	Description     string   `json:"description"`
	SalaryMin       *int64   `json:"salary_min"`
	SalaryMax       *int64   `json:"salary_max"`
	Currency        *string  `json:"currency"`
	ExperienceMin   *float64 `json:"experience_min"`
	City            *string  `json:"city"`
	WorkFormat      *string  `json:"work_format"`
	EmploymentType  *string  `json:"employment_type"`
	RequiredSkills  []string `json:"required_skills"`
	PreferredSkills []string `json:"preferred_skills"`
	URL             string   `json:"-"`
	Source          string   `json:"-"`
	SourceCode      string   `json:"-"`
}

type Evaluation struct {
	VacancyID             int64    `json:"vacancy_id"`
	Score                 *int     `json:"score"`
	MatchedRequirements   []string `json:"matched_requirements"`
	UnmatchedRequirements []string `json:"unmatched_requirements"`
	Summary               string   `json:"summary"`
}

func (e Evaluation) Validate() error {
	if e.VacancyID <= 0 || e.Score == nil || *e.Score < 0 || *e.Score > 100 ||
		strings.TrimSpace(e.Summary) == "" || !validText(e.Summary, 500) ||
		!validList(e.MatchedRequirements, 12, 250) || !validList(e.UnmatchedRequirements, 12, 250) {
		return errors.New("invalid vacancy evaluation")
	}
	return nil
}

type Match struct {
	Vacancy    Vacancy
	Evaluation Evaluation
}

func normalizeList(values []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, value := range values {
		value = strings.TrimSpace(value)
		key := strings.ToLower(value)
		if value != "" && !seen[key] {
			seen[key] = true
			result = append(result, value)
		}
	}
	return result
}

func validText(value string, max int) bool {
	return !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= max
}

func validList(values []string, maxItems, maxLength int) bool {
	if len(values) > maxItems {
		return false
	}
	for _, value := range values {
		if !validText(value, maxLength) {
			return false
		}
	}
	return true
}

func validCurrency(value string) bool {
	if len(value) != 3 {
		return false
	}
	for _, char := range value {
		if char < 'A' || char > 'Z' {
			return false
		}
	}
	return true
}
