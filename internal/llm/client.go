package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"jobbot/internal/model"
)

//go:embed prompts/criteria.txt
var criteriaPrompt string

//go:embed prompts/resume.txt
var resumePrompt string

//go:embed prompts/rank.txt
var rankPrompt string

const Endpoint = "https://openrouter.ai/api/v1/chat/completions"

type Client struct {
	HTTP        *http.Client
	URL         string
	Key         string
	Model       string
	MaxTokens   int
	Temperature float64
	JSONMode    bool
}

func (c Client) Fingerprint(task string) string {
	prompts := map[string]string{"criteria": criteriaPrompt, "resume": resumePrompt, "rank": rankPrompt}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%d/%g/%t/%s",
		c.Model, c.MaxTokens, c.Temperature, c.JSONMode, prompts[task]))))
}

func (c Client) Criteria(ctx context.Context, text string) (model.Criteria, error) {
	var result model.Criteria
	err := c.complete(ctx, criteriaPrompt, map[string]string{"request": text}, &result, result.Validate)
	return result, err
}

func (c Client) Resume(ctx context.Context, text string) (model.Resume, error) {
	var result model.Resume
	err := c.complete(ctx, resumePrompt, map[string]string{"resume": text}, &result, result.Validate)
	return result, err
}

func (c Client) Rank(ctx context.Context, criteria model.Criteria, resume *model.Resume, vacancies []model.Vacancy) ([]model.Evaluation, error) {
	compact := make([]model.Vacancy, len(vacancies))
	copy(compact, vacancies)
	want := make(map[int64]bool)
	for i := range compact {
		compact[i].Description = LimitText(compact[i].Description, 2600)
		want[compact[i].ID] = true
	}
	var result struct {
		Evaluations []model.Evaluation `json:"evaluations"`
	}
	check := func() error {
		seen := make(map[int64]bool)
		if len(result.Evaluations) != len(want) {
			return errors.New("unexpected number of evaluations")
		}
		for _, e := range result.Evaluations {
			if !want[e.VacancyID] || seen[e.VacancyID] || e.Validate() != nil {
				return errors.New("invalid or duplicated evaluation")
			}
			seen[e.VacancyID] = true
		}
		return nil
	}
	err := c.complete(ctx, rankPrompt, map[string]any{
		"criteria": criteria, "resume": resume, "vacancies": compact,
	}, &result, check)
	return result.Evaluations, err
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c Client) complete(ctx context.Context, prompt string, input, target any, validate func() error) error {
	data, err := json.Marshal(input)
	if err != nil {
		return errors.New("could not encode OpenRouter input")
	}
	payload := map[string]any{
		"model": c.Model, "temperature": c.Temperature, "max_tokens": c.MaxTokens,
		"messages": []message{{Role: "system", Content: prompt}, {Role: "user", Content: string(data)}},
	}
	if c.JSONMode {
		payload["response_format"] = map[string]string{"type": "json_object"}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return errors.New("could not encode OpenRouter request")
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt != 0 {
			timer := time.NewTimer(350 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}

		reply, retry, err := c.request(ctx, body)
		if err != nil {
			if !retry || attempt == 1 {
				return err
			}
			continue
		}
		if err := decode(reply, target, validate); err == nil {
			return nil
		}
	}
	return errors.New("invalid structured OpenRouter response")
}

func decode(reply string, target any, validate func() error) error {
	reply = strings.TrimSpace(reply)
	if strings.HasPrefix(reply, "```") && strings.HasSuffix(reply, "```") {
		if _, rest, ok := strings.Cut(reply, "\n"); ok {
			reply = strings.TrimSpace(strings.TrimSuffix(rest, "```"))
		}
	}
	// Reset the result so a retry cannot reuse fields from a preceding invalid reply.
	switch value := target.(type) {
	case *model.Criteria:
		*value = model.Criteria{}
	case *model.Resume:
		*value = model.Resume{}
	default:
		if err := json.Unmarshal([]byte(`{"evaluations":null}`), target); err != nil {
			return err
		}
	}
	if !strings.HasPrefix(reply, "{") {
		return errors.New("expected a JSON object")
	}
	decoder := json.NewDecoder(strings.NewReader(reply))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("trailing LLM data")
	}
	return validate()
}

func (c Client) request(ctx context.Context, body []byte) (string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return "", false, errors.New("invalid OpenRouter endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return "", ctx.Err() == nil, errors.New("OpenRouter transport error")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", resp.StatusCode == 408 || resp.StatusCode == 429 || resp.StatusCode >= 500,
			fmt.Errorf("OpenRouter HTTP %d", resp.StatusCode)
	}

	var result struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result); err != nil ||
		len(result.Choices) == 0 || strings.TrimSpace(result.Choices[0].Message.Content) == "" {
		return "", true, errors.New("invalid OpenRouter envelope")
	}
	return result.Choices[0].Message.Content, false, nil
}

func LimitText(text string, limit int) string {
	for offset := range text {
		if limit == 0 {
			return text[:offset]
		}
		limit--
	}
	return text
}
