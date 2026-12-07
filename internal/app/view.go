package app

import (
	"fmt"
	"strconv"
	"strings"

	"jobbot/internal/llm"
	"jobbot/internal/model"
	"jobbot/internal/telegram"
)

func criteriaText(c *model.Criteria) string {
	if c == nil {
		return "Критерии пока не заданы."
	}
	var text strings.Builder
	if c.Position != "" {
		fmt.Fprintf(&text, "Специальность: %s\n", c.Position)
	}
	list(&text, "Навыки", c.Skills)
	if c.ExperienceYears != nil {
		fmt.Fprintf(&text, "Опыт: %s г.\n", years(*c.ExperienceYears))
	}
	if c.SalaryMin != nil {
		fmt.Fprintf(&text, "Зарплата: от %s\n", salary(c.SalaryMin, nil, c.Currency))
	}
	list(&text, "Города", c.Cities)
	var formats []string
	for _, format := range c.WorkFormats {
		formats = append(formats, displayFormat(format))
	}
	list(&text, "Формат работы", formats)
	list(&text, "Исключения", c.ExcludedRequirements)
	list(&text, "Предпочтения", c.AdditionalPreferences)
	return strings.TrimSpace(text.String())
}

func vacancyText(match model.Match, detailed bool) string {
	v, e := match.Vacancy, match.Evaluation
	var text strings.Builder
	text.WriteString(v.Title + "\n")
	if v.Company != nil {
		fmt.Fprintf(&text, "Компания: %s\n", *v.Company)
	}
	currency := ""
	if v.Currency != nil {
		currency = *v.Currency
	}
	fmt.Fprintf(&text, "Зарплата: %s\n", vacancySalary(v.SalaryMin, v.SalaryMax, currency))
	if v.City != nil {
		fmt.Fprintf(&text, "Город: %s\n", *v.City)
	}
	if v.WorkFormat != nil {
		fmt.Fprintf(&text, "Формат работы: %s\n", displayFormat(*v.WorkFormat))
	}
	if v.ExperienceMin != nil {
		fmt.Fprintf(&text, "Опыт: от %s г.\n", years(*v.ExperienceMin))
	}
	if detailed && v.EmploymentType != nil {
		fmt.Fprintf(&text, "Занятость: %s\n", employment(*v.EmploymentType))
	}
	fmt.Fprintf(&text, "Соответствие: %d%%\n", *e.Score)
	list(&text, "Подходит", e.MatchedRequirements)
	list(&text, "Возможные несоответствия", e.UnmatchedRequirements)
	fmt.Fprintf(&text, "%s\nИсточник: %s", short(e.Summary, 350), v.Source)
	if detailed && v.Description != "" {
		text.WriteString("\n\n" + short(v.Description, 1600))
	}
	return text.String()
}

func vacancyButtons(v model.Vacancy) telegram.Keyboard {
	keyboard := telegram.Keyboard{{{Text: "Открыть оригинал", URL: v.URL}}}
	if v.SourceCode == "arbeitnow" {
		keyboard = append(keyboard, []telegram.Button{{Text: "Arbeitnow", URL: "https://www.arbeitnow.com/"}})
	}
	return keyboard
}

func vacancySalary(minimum, maximum *int64, currency string) string {
	if minimum == nil && maximum == nil {
		return "не указана"
	}
	if minimum != nil && maximum == nil {
		return "от " + salary(minimum, maximum, currency)
	}
	if minimum == nil {
		return "до " + salary(minimum, maximum, currency)
	}
	return salary(minimum, maximum, currency)
}

func salary(minimum, maximum *int64, currency string) string {
	var value string
	switch {
	case minimum == nil:
		value = amount(*maximum)
	case maximum == nil || *minimum == *maximum:
		value = amount(*minimum)
	default:
		value = amount(*minimum) + "–" + amount(*maximum)
	}
	if currency == "RUB" {
		currency = "₽"
	}
	return strings.TrimSpace(value + " " + currency)
}

func amount(value int64) string {
	raw := strconv.FormatInt(value, 10)
	var formatted strings.Builder
	for i, char := range raw {
		if i > 0 && (len(raw)-i)%3 == 0 {
			formatted.WriteByte(' ')
		}
		formatted.WriteRune(char)
	}
	return formatted.String()
}

func displayFormat(format string) string {
	labels := map[string]string{"remote": "удалённый", "hybrid": "гибридный", "onsite": "в офисе"}
	return labels[format]
}

func employment(value string) string {
	switch value {
	case "full_time":
		return "полная"
	case "part_time":
		return "частичная"
	case "contract":
		return "проектная"
	default:
		return value
	}
}

func years(value float64) string {
	return strings.ReplaceAll(strconv.FormatFloat(value, 'f', -1, 64), ".", ",")
}

func list(text *strings.Builder, label string, values []string) {
	if len(values) > 0 {
		fmt.Fprintf(text, "%s: %s\n", label, short(strings.Join(values, ", "), 550))
	}
}

func short(text string, limit int) string {
	limited := llm.LimitText(text, limit)
	if limited != text {
		return limited + "…"
	}
	return limited
}
