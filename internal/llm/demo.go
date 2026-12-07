package llm

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"jobbot/internal/model"
)

// Demo uses deterministic rules for the explicitly selected demo-offline mode.
type Demo struct{}

var (
	goSkill = regexp.MustCompile(`(?i)\b(?:go|golang)\b`)
	years   = regexp.MustCompile(`(?i)([0-9]{1,2})(?:[.,]([0-9]))?\s*(?:год|года|лет|years?)`)
	salary  = regexp.MustCompile(`(?i)(?:от|from)\s*(\d{2,3}(?:[ ]?\d{3})?)(?:\s*(тыс\.?|k))?`)
)

func (Demo) Fingerprint(task string) string { return "demo-offline-v1/" + task }

func (Demo) Criteria(_ context.Context, query string) (model.Criteria, error) {
	c := model.Criteria{}
	text := strings.ToLower(query)
	c.Skills = demoSkills(text)
	switch {
	case strings.Contains(text, "backend") || strings.Contains(text, "бэкенд") || goSkill.MatchString(text):
		c.Position, c.PositionTerms = "Backend Developer", []string{"backend", "бэкенд", "серверн", "go developer"}
	case strings.Contains(text, "frontend") || strings.Contains(text, "фронтенд"):
		c.Position, c.PositionTerms = "Frontend Developer", []string{"frontend", "фронтенд"}
	case strings.Contains(text, "python"):
		c.Position, c.PositionTerms = "Python Developer", []string{"python"}
	}
	if strings.Contains(text, "удал") || strings.Contains(text, "remote") {
		c.WorkFormats = []string{"remote"}
	}
	if strings.Contains(text, "новосибирск") {
		c.Cities = []string{"Новосибирск"}
	}
	c.ExperienceYears = demoYears(text)
	if match := salary.FindStringSubmatch(text); len(match) > 0 {
		amount, _ := strconv.ParseInt(strings.ReplaceAll(match[1], " ", ""), 10, 64)
		if match[2] != "" && amount < 1000 {
			amount *= 1000
		}
		c.SalaryMin = &amount
		if strings.Contains(text, "руб") || strings.Contains(text, "₽") {
			c.Currency = "RUB"
		}
	}
	err := c.Validate()
	return c, err
}

func (Demo) Resume(_ context.Context, text string) (model.Resume, error) {
	r := model.Resume{Skills: demoSkills(text), ExperienceYears: demoYears(text)}
	for _, skill := range r.Skills {
		if skill == "Go" || skill == "Python" || skill == "TypeScript" {
			r.Languages = append(r.Languages, skill)
		} else {
			r.Technologies = append(r.Technologies, skill)
		}
	}
	err := r.Validate()
	return r, err
}

func (Demo) Rank(_ context.Context, criteria model.Criteria, resume *model.Resume, vacancies []model.Vacancy) ([]model.Evaluation, error) {
	result := make([]model.Evaluation, 0, len(vacancies))
	for _, vacancy := range vacancies {
		score := 68
		corpus := strings.ToLower(vacancy.Title + " " + vacancy.Description + " " + strings.Join(vacancy.RequiredSkills, " "))
		e := model.Evaluation{
			VacancyID: vacancy.ID, Score: &score,
			Summary: "Учебная оценка по совпадениям в данных вакансии.",
		}
		skills := criteria.Skills
		if len(skills) == 0 && resume != nil {
			skills = resume.Skills
		}
		for _, skill := range skills {
			matched := strings.Contains(corpus, strings.ToLower(skill))
			if strings.EqualFold(skill, "Go") {
				matched = goSkill.MatchString(corpus)
			}
			if matched {
				score += 10
				e.MatchedRequirements = append(e.MatchedRequirements, skill)
			} else {
				score -= 5
				e.UnmatchedRequirements = append(e.UnmatchedRequirements, skill)
			}
		}
		if vacancy.WorkFormat != nil && *vacancy.WorkFormat == "remote" {
			score += 6
		}
		score = min(100, max(0, score))
		result = append(result, e)
	}
	return result, nil
}

func demoYears(text string) *float64 {
	if match := years.FindStringSubmatch(text); len(match) > 0 {
		value, _ := strconv.ParseFloat(match[1]+"."+match[2], 64)
		return &value
	}
	return nil
}

func demoSkills(text string) []string {
	text = strings.ToLower(text)
	var skills []string
	if goSkill.MatchString(text) {
		skills = append(skills, "Go")
	}
	for _, skill := range []string{"Python", "PostgreSQL", "Docker", "TypeScript", "React", "SQL", "Git"} {
		if regexp.MustCompile(`\b` + strings.ToLower(skill) + `\b`).MatchString(text) {
			skills = append(skills, skill)
		}
	}
	return skills
}
