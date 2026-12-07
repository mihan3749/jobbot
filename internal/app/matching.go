package app

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"jobbot/internal/model"
	"jobbot/internal/telegram"
)

const pageSize = 10
const evaluationBatch = 5

func (a *App) rank(ctx context.Context, p model.Profile, vacancies []model.Vacancy) ([]model.Match, error) {
	if len(vacancies) == 0 {
		return nil, nil
	}
	a.rankMu.Lock()
	defer a.rankMu.Unlock()

	key := fmt.Sprintf("%d/%s", p.Revision, a.llm.Fingerprint("rank"))
	ids := make([]int64, 0, len(vacancies))
	for _, vacancy := range vacancies {
		ids = append(ids, vacancy.ID)
	}
	values, err := a.store.Cached(ctx, p, key, ids)
	if err != nil {
		return nil, err
	}
	var missing []model.Vacancy
	for _, vacancy := range vacancies {
		if _, ok := values[vacancy.ID]; !ok {
			missing = append(missing, vacancy)
		}
	}
	for batch := range slices.Chunk(missing, evaluationBatch) {
		evaluations, err := a.llm.Rank(ctx, *p.Criteria, p.Resume, batch)
		if err != nil {
			return nil, err
		}
		if err := a.store.SaveEvaluations(ctx, p, key, evaluations); err != nil {
			return nil, err
		}
		for _, evaluation := range evaluations {
			values[evaluation.VacancyID] = evaluation
		}
	}
	result := make([]model.Match, 0, len(vacancies))
	for _, vacancy := range vacancies {
		evaluation, ok := values[vacancy.ID]
		if !ok || evaluation.Score == nil {
			return nil, fmt.Errorf("missing score for vacancy")
		}
		result = append(result, model.Match{Vacancy: vacancy, Evaluation: evaluation})
	}
	slices.SortStableFunc(result, func(a, b model.Match) int {
		return *b.Evaluation.Score - *a.Evaluation.Score
	})
	return result, nil
}

func (a *App) search(ctx context.Context, id int64) error {
	p, err := a.store.Profile(ctx, id)
	if err != nil {
		return err
	}
	if p.Criteria == nil {
		return a.telegram.Send(ctx, id, "Сначала задайте критерии с помощью /criteria.", nil)
	}
	d := a.state(id)
	d.search = nil
	candidates, err := a.store.Candidates(ctx, p, a.config.CandidateLimit, false, a.config.Mode != "live")
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		return a.telegram.Send(ctx, id, a.modeNotice()+"По заданным критериям вакансий пока нет.", nil)
	}
	if err := a.telegram.Send(ctx, id, a.modeNotice()+"Оцениваю найденные вакансии…", nil); err != nil {
		return err
	}
	matches, err := a.rank(ctx, p, candidates)
	if err != nil {
		log.Printf("Search evaluation failed (%v)", err)
		return a.telegram.Send(ctx, id, "Не удалось получить оценки вакансий. Попробуйте /search ещё раз.", nil)
	}
	d.search = &searchResults{token: a.token(), rows: matches}
	return a.sendPage(ctx, id, d.search, 0)
}

func (a *App) searchCallback(ctx context.Context, id int64, data string) error {
	parts := strings.Split(data, ":")
	if len(parts) != 3 || (parts[0] != "page" && parts[0] != "vacancy") {
		return a.telegram.Send(ctx, id, "Действие недоступно. Используйте /help.", nil)
	}
	search := a.state(id).search
	index, err := strconv.Atoi(parts[2])
	if err != nil || search == nil || search.token != parts[1] || index < 0 || index >= len(search.rows) {
		return a.telegram.Send(ctx, id, "Выдача устарела. Выполните /search снова.", nil)
	}
	if parts[0] == "page" {
		return a.sendPage(ctx, id, search, index)
	}
	match := search.rows[index]
	keyboard := vacancyButtons(match.Vacancy)
	back := fmt.Sprintf("page:%s:%d", search.token, index/pageSize*pageSize)
	keyboard = append(keyboard, []telegram.Button{{Text: "К результатам", Data: back}})
	return a.telegram.Send(ctx, id, a.modeNotice()+vacancyText(match, true), keyboard)
}

func (a *App) sendPage(ctx context.Context, id int64, search *searchResults, offset int) error {
	var text strings.Builder
	text.WriteString(a.modeNotice())
	end := min(len(search.rows), offset+pageSize)
	fmt.Fprintf(&text, "Вакансии %d–%d из %d\n\n", offset+1, end, len(search.rows))
	var keyboard telegram.Keyboard
	var row []telegram.Button
	for i, match := range search.rows[offset:end] {
		index := offset + i
		name := short(match.Vacancy.Title, 85)
		if match.Vacancy.Company != nil {
			name += " · " + short(*match.Vacancy.Company, 40)
		}
		fmt.Fprintf(&text, "%d. %s — %d%%\n", index+1, name, *match.Evaluation.Score)
		row = append(row, telegram.Button{
			Text: strconv.Itoa(index + 1), Data: fmt.Sprintf("vacancy:%s:%d", search.token, index),
		})
		if len(row) == 5 || index == end-1 {
			keyboard = append(keyboard, row)
			row = nil
		}
	}
	var navigation []telegram.Button
	if offset >= pageSize {
		navigation = append(navigation, telegram.Button{Text: "Назад", Data: fmt.Sprintf("page:%s:%d", search.token, offset-pageSize)})
	}
	if end < len(search.rows) {
		navigation = append(navigation, telegram.Button{Text: "Дальше", Data: fmt.Sprintf("page:%s:%d", search.token, end)})
	}
	if len(navigation) > 0 {
		keyboard = append(keyboard, navigation)
	}
	return a.telegram.Send(ctx, id, text.String(), keyboard)
}

func (a *App) NotificationLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Duration(a.config.NotificationInterval) * time.Second)
	defer ticker.Stop()
	for {
		if err := a.NotifyOnce(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Notification scan failed (%T)", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *App) NotifyOnce(ctx context.Context) error {
	users, err := a.store.Subscribers(ctx)
	if err != nil {
		return err
	}
	for _, id := range users {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := a.notifyUser(ctx, id); err != nil {
			log.Printf("Subscriber scan failed (%T)", err)
		}
	}
	return nil
}

func (a *App) notifyUser(ctx context.Context, id int64) error {
	p, err := a.store.Profile(ctx, id)
	if err != nil || p.SubscribedAt == nil || p.Criteria == nil {
		return err
	}
	candidates, err := a.store.Candidates(ctx, p, a.config.CandidateLimit, true, a.config.Mode != "live")
	if err != nil {
		return err
	}
	matches, err := a.rank(ctx, p, candidates)
	if err != nil {
		return err
	}
	for _, match := range matches {
		if *match.Evaluation.Score < a.config.NotificationScore {
			if _, err := a.store.ClaimNotification(ctx, p, match.Vacancy.ID, "skipped"); err != nil {
				return err
			}
			continue
		}
		claimed, err := a.store.ClaimNotification(ctx, p, match.Vacancy.ID, "reserved")
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		send := a.telegram.Send(ctx, id, a.modeNotice()+"Новая вакансия\n\n"+vacancyText(match, false), vacancyButtons(match.Vacancy))
		if send != nil {
			log.Print(send)
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = a.store.FinishNotification(writeCtx, id, match.Vacancy.ID, send == nil)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}
