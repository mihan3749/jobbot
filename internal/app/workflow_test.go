package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"jobbot/internal/config"
	"jobbot/internal/llm"
	"jobbot/internal/model"
	"jobbot/internal/store"
	"jobbot/internal/telegram"
)

func TestBotWorkflow(t *testing.T) {
	db, ctx := testDatabase(t)
	const userID = int64(10001)
	type sentMessage struct {
		Text   string `json:"text"`
		Markup struct {
			Keyboard telegram.Keyboard `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	var sent []sentMessage
	var sentMu sync.Mutex
	lastMessage := func() sentMessage {
		sentMu.Lock()
		defer sentMu.Unlock()
		return sent[len(sent)-1]
	}
	var downloaded, criteriaRequests, rankRequests, invalidRequests atomic.Int32
	var expectResume atomic.Bool
	telegramAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/botfake/sendMessage":
			var message sentMessage
			if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sentMu.Lock()
			sent = append(sent, message)
			sentMu.Unlock()
			fmt.Fprint(w, `{"ok":true,"result":{}}`)
		case "/botfake/answerCallbackQuery":
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		case "/botfake/getFile":
			fmt.Fprint(w, `{"ok":true,"result":{"file_path":"docs/test.txt"}}`)
		case "/file/botfake/docs/test.txt":
			downloaded.Add(1)
			fmt.Fprint(w, "Имя: Тестовый Пользователь\nGo, PostgreSQL, опыт 1 год\ncontact@example.org")
		default:
			t.Errorf("unexpected Telegram path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer telegramAPI.Close()

	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages  []struct{ Content string }
			MaxTokens json.RawMessage `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Messages) != 2 {
			t.Error("unexpected OpenRouter request body")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if in.MaxTokens != nil {
			t.Error("the OpenRouter request specifies a token budget")
		}
		input := in.Messages[1].Content
		if strings.Contains(input, "contact@example.org") || strings.Contains(input, "Тестовый Пользователь") {
			t.Error("resume contact sent to OpenRouter")
		}
		var answer any
		switch {
		case strings.Contains(input, `"vacancies":`):
			rankRequests.Add(1)
			var request struct {
				Vacancies []model.Vacancy
				Resume    *model.Resume
			}
			if err := json.Unmarshal([]byte(input), &request); err != nil {
				t.Error(err)
			}
			if expectResume.Load() && (request.Resume == nil || len(request.Resume.Skills) != 2) {
				t.Error("processed resume missing in ranking request")
			}
			if !expectResume.Load() && request.Resume != nil {
				t.Error("ranking request retained the deleted resume")
			}
			evaluations := make([]model.Evaluation, 0, len(request.Vacancies))
			for _, v := range request.Vacancies {
				score := 94 - int(v.ID%10)
				if strings.Contains(v.Title, "Low score") {
					score = 40
				}
				evaluations = append(evaluations, model.Evaluation{VacancyID: v.ID, Score: &score, Summary: "Подходит по основным критериям."})
			}
			answer = map[string]any{"evaluations": evaluations}
		case strings.Contains(input, `"resume":`):
			answer = model.Resume{Position: "Backend", Skills: []string{"Go", "PostgreSQL"}, Languages: []string{"Go"}}
		default:
			criteriaRequests.Add(1)
			if strings.Contains(input, "bad response") {
				invalidRequests.Add(1)
				fmt.Fprint(w, `{"choices":[{"message":{"content":"broken JSON"}}]}`)
				return
			}
			salary, years := int64(120000), 1.0
			answer = model.Criteria{
				Position: "Backend Developer", PositionTerms: []string{"Backend", "бэкенд"},
				Skills: []string{"Go"}, SalaryMin: &salary, Currency: "RUB",
				ExperienceYears: &years, WorkFormats: []string{"remote"}, Cities: []string{"Новосибирск"},
			}
		}
		content, err := json.Marshal(answer)
		if err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": string(content)}}},
		})
	}))
	defer router.Close()

	client := telegram.Client{HTTP: telegramAPI.Client(), BaseURL: telegramAPI.URL, Token: "fake"}
	engine := llm.Client{HTTP: router.Client(), URL: router.URL, Model: "fake", Key: "fake"}
	a := New(config.Config{CandidateLimit: 25, NotificationScore: 75, Mode: "live"}, db, engine, client)
	user := telegram.User{ID: userID}
	chat := telegram.Chat{ID: userID, Type: "private"}
	text := func(value string) {
		t.Helper()
		update := telegram.Update{Message: &telegram.Message{Chat: chat, From: &user, Text: value}}
		if err := a.Handle(ctx, "jobbot", update); err != nil {
			t.Fatal(err)
		}
	}
	callback := func(data string) {
		t.Helper()
		update := telegram.Update{Callback: &telegram.Callback{ID: "c", Data: data, From: user, Message: &telegram.Message{Chat: chat}}}
		if err := a.Handle(ctx, "jobbot", update); err != nil {
			t.Fatal(err)
		}
	}
	upload := func() {
		t.Helper()
		message := telegram.Message{Chat: chat, From: &user, Document: &telegram.Document{FileID: "file", Filename: "resume.txt"}}
		if err := a.Handle(ctx, "jobbot", telegram.Update{Message: &message}); err != nil {
			t.Fatal(err)
		}
	}
	profile := func() model.Profile {
		t.Helper()
		p, err := db.Profile(ctx, userID)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	button := func(label string) string {
		t.Helper()
		for _, row := range lastMessage().Markup.Keyboard {
			for _, button := range row {
				if button.Text == label {
					return button.Data
				}
			}
		}
		t.Fatalf("button %q is missing", label)
		return ""
	}

	text("/start")
	text("/start")
	if p := profile(); p.Criteria != nil || p.SubscribedAt != nil {
		t.Fatalf("incorrect initial profile %+v", p)
	}
	query := "Ищу backend на Go, опыт 1 год от 120 тыс. рублей, удалённо в Новосибирске"
	text(query)
	text("/criteria " + query)
	if criteriaRequests.Load() != 1 {
		t.Fatalf("criteria requests %d", criteriaRequests.Load())
	}
	text("bad response")
	if invalidRequests.Load() != 2 || profile().Query != query {
		t.Fatal("invalid response did not retry twice and preserve prior criteria")
	}

	upload()
	if downloaded.Load() != 0 {
		t.Fatal("resume downloaded before consent")
	}
	callback("resume:consent")
	upload()
	if downloaded.Load() != 1 || profile().Resume == nil {
		t.Fatal("resume was not processed")
	}
	expectResume.Store(true)
	for i := 0; i < 12; i++ {
		addVacancy(t, ctx, db, fmt.Sprintf("Backend Go %02d", i), "NULL", "NULL", "NULL", "NULL", "NULL", "'{}'")
	}
	for _, specimen := range []struct{ title, lower, upper, currency, city, experience, skills string }{
		{"Backend low salary", "90000", "100000", "'RUB'", "NULL", "NULL", "'{}'"},
		{"Backend wrong city", "NULL", "NULL", "NULL", "'Москва'", "NULL", "'{}'"},
		{"Backend senior", "NULL", "NULL", "NULL", "NULL", "3", "'{}'"},
		{"Backend wrong skills", "NULL", "NULL", "NULL", "NULL", "NULL", "ARRAY['Java']"},
		{"Frontend irrelevant", "NULL", "NULL", "NULL", "NULL", "NULL", "'{}'"},
	} {
		addVacancy(t, ctx, db, specimen.title, specimen.lower, specimen.upper, specimen.currency, specimen.city, specimen.experience, specimen.skills)
	}
	candidates, err := db.Candidates(ctx, profile(), 25, false, false)
	if err != nil || len(candidates) != 12 {
		t.Fatalf("SQL candidate count %d error %v", len(candidates), err)
	}
	text("/search")
	if a.state(userID).search == nil || len(a.state(userID).search.rows) != 12 {
		t.Fatal("ranked results missing")
	}
	sortedScores := make([]int, 0, 12)
	for _, m := range a.state(userID).search.rows {
		sortedScores = append(sortedScores, -*m.Evaluation.Score)
	}
	if !slices.IsSorted(sortedScores) || !strings.Contains(lastMessage().Text, "1–10 из 12") {
		t.Fatal("incorrect sorting or first-page size")
	}
	callback(button("Дальше"))
	if !strings.Contains(lastMessage().Text, "11–12 из 12") {
		t.Fatal("second page not shown")
	}
	callback(button("11"))
	if k := lastMessage().Markup.Keyboard; len(k) == 0 || !strings.HasPrefix(k[0][0].URL, "https://example.com/") {
		t.Fatal("original vacancy URL missing")
	}
	text("/search")
	if rankRequests.Load() != 3 {
		t.Fatalf("rank cache missed, calls %d", rankRequests.Load())
	}

	callback("subscriptions:on")
	if err := a.NotifyOnce(ctx); err != nil {
		t.Fatal(err)
	}
	newID := addVacancy(t, ctx, db, "New Backend Go", "NULL", "NULL", "NULL", "NULL", "NULL", "ARRAY['Go']")
	lowID := addVacancy(t, ctx, db, "Low score Backend Go", "NULL", "NULL", "NULL", "NULL", "NULL", "ARRAY['Go']")
	for range 2 {
		if err := a.NotifyOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var status, lowStatus string
	if err := db.Pool.QueryRow(ctx, "SELECT status FROM notifications WHERE user_id=$1 AND vacancy_id=$2", userID, newID).Scan(&status); err != nil || status != "sent" {
		t.Fatalf("notification status %q error %v", status, err)
	}
	if err := db.Pool.QueryRow(ctx, "SELECT status FROM notifications WHERE user_id=$1 AND vacancy_id=$2", userID, lowID).Scan(&lowStatus); err != nil || lowStatus != "skipped" {
		t.Fatalf("low-score status %q error %v", lowStatus, err)
	}
	notifications := 0
	sentMu.Lock()
	for _, message := range sent {
		if strings.HasPrefix(message.Text, "Новая вакансия\n") {
			notifications++
		}
	}
	sentMu.Unlock()
	if notifications != 1 {
		t.Fatalf("expected one notification, got %d", notifications)
	}

	callback("subscriptions:off")
	addVacancy(t, ctx, db, "Backend after unsubscribing", "NULL", "NULL", "NULL", "NULL", "NULL", "'{}'")
	if err := a.NotifyOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var total int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id=$1", userID).Scan(&total); err != nil || total != 2 || profile().SubscribedAt != nil {
		t.Fatalf("unsubscribe failed, total %d error %v", total, err)
	}

	callback("resume:delete")
	if profile().Resume != nil {
		t.Fatal("resume still present")
	}
	expectResume.Store(false)
	text("/search")
	if a.state(userID).search == nil || len(a.state(userID).search.rows) != 15 {
		t.Fatal("search without a resume failed")
	}
	text("/delete_data")
	callback(button("Удалить данные"))
	if _, err := db.Profile(ctx, userID); err != pgx.ErrNoRows {
		t.Fatalf("expected missing profile, got %v", err)
	}
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE user_id=$1", userID).Scan(&total); err != nil || total != 0 {
		t.Fatalf("user history was not deleted, total %d error %v", total, err)
	}
}

func testDatabase(t *testing.T) (store.Store, context.Context) {
	t.Helper()
	dsn := os.Getenv("JOBBOT_TEST_DATABASE")
	if dsn == "" {
		t.Skip("requires JOBBOT_TEST_DATABASE")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	schema := fmt.Sprintf("jobbot_test_%d", time.Now().UnixNano())
	identifier := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+identifier); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+identifier+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	isolated, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(isolated.Close)
	for range 2 {
		if err := store.Migrate(ctx, isolated); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := isolated.Exec(ctx, "INSERT INTO sources VALUES ('test', 'Test Source', 'test')"); err != nil {
		t.Fatal(err)
	}
	return store.Store{Pool: isolated}, ctx
}

func addVacancy(t *testing.T, ctx context.Context, db store.Store, title, lower, upper, currency, city, experience, skills string) int64 {
	t.Helper()
	url := fmt.Sprintf("https://example.com/%d", time.Now().UnixNano())
	sql := fmt.Sprintf(`INSERT INTO vacancies
		(source_code,url,canonical_url,content_hash,title,salary_min,salary_max,currency,city,experience_min,required_skills)
		VALUES ('test',$1,$1,$1,$2,%s,%s,%s,%s,%s,%s) RETURNING id`, lower, upper, currency, city, experience, skills)
	var id int64
	if err := db.Pool.QueryRow(ctx, sql, url, title).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
