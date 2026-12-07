package store

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"jobbot/internal/model"
)

type Store struct {
	Pool *pgxpool.Pool
}

func (s Store) Register(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, "INSERT INTO users (telegram_id) VALUES ($1) ON CONFLICT DO NOTHING", id)
	return err
}

func (s Store) Profile(ctx context.Context, id int64) (model.Profile, error) {
	p := model.Profile{UserID: id}
	err := s.Pool.QueryRow(ctx, `SELECT COALESCE(p.query_text, ''), p.criteria, COALESCE(p.revision, 0),
		r.profile, COALESCE(r.input_hash, ''), u.subscribed_at
		FROM users u LEFT JOIN search_profiles p ON p.user_id = u.telegram_id
		LEFT JOIN resumes r ON r.user_id = u.telegram_id WHERE u.telegram_id = $1`, id).
		Scan(&p.Query, &p.Criteria, &p.Revision, &p.Resume, &p.ResumeHash, &p.SubscribedAt)
	return p, err
}

func (s Store) SaveCriteria(ctx context.Context, id int64, query string, criteria model.Criteria) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		changed, err := tx.Exec(ctx, `INSERT INTO search_profiles (user_id, query_text, criteria)
			VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET query_text = EXCLUDED.query_text, criteria = EXCLUDED.criteria,
			revision = search_profiles.revision + 1, updated_at = clock_timestamp()
			WHERE (search_profiles.query_text, search_profiles.criteria) IS DISTINCT FROM
			      (EXCLUDED.query_text, EXCLUDED.criteria)`, id, query, criteria)
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM vacancy_matches WHERE user_id = $1", id)
		return err
	})
}

func (s Store) SaveResume(ctx context.Context, id int64, hash string, resume model.Resume) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		changed, err := tx.Exec(ctx, `INSERT INTO resumes (user_id, profile, input_hash) VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET profile = EXCLUDED.profile, input_hash = EXCLUDED.input_hash,
			updated_at = clock_timestamp() WHERE resumes.input_hash <> EXCLUDED.input_hash`, id, resume, hash)
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		return invalidate(ctx, tx, id)
	})
}

func (s Store) DeleteResume(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		changed, err := tx.Exec(ctx, "DELETE FROM resumes WHERE user_id = $1", id)
		if err != nil || changed.RowsAffected() == 0 {
			return err
		}
		return invalidate(ctx, tx, id)
	})
}

func invalidate(ctx context.Context, tx pgx.Tx, id int64) error {
	if _, err := tx.Exec(ctx, "UPDATE search_profiles SET revision = revision + 1 WHERE user_id = $1", id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM vacancy_matches WHERE user_id = $1", id)
	return err
}

func (s Store) Subscribe(ctx context.Context, id int64, enabled bool) error {
	result, err := s.Pool.Exec(ctx, `UPDATE users u SET subscribed_at = CASE
		WHEN $2 THEN COALESCE(u.subscribed_at, clock_timestamp()) ELSE NULL END
		WHERE telegram_id = $1 AND (NOT $2 OR EXISTS
			(SELECT 1 FROM search_profiles p WHERE p.user_id = u.telegram_id))`, id, enabled)
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (s Store) DeleteUser(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, "DELETE FROM users WHERE telegram_id = $1", id)
	return err
}

func (s Store) Subscribers(ctx context.Context) ([]int64, error) {
	rows, err := s.Pool.Query(ctx, "SELECT telegram_id FROM users WHERE subscribed_at IS NOT NULL ORDER BY telegram_id")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

//go:embed candidates.sql
var candidateSQL string

func (s Store) Candidates(ctx context.Context, p model.Profile, limit int, notification, demo bool) ([]model.Vacancy, error) {
	if p.Criteria == nil {
		return nil, fmt.Errorf("search criteria are missing")
	}
	c := p.Criteria
	rows, err := s.Pool.Query(ctx, candidateSQL,
		p.UserID, notification, p.SubscribedAt, demo, c.PositionTerms, c.SalaryMin, c.Currency,
		c.Cities, c.WorkFormats, c.ExperienceYears, c.Skills, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (model.Vacancy, error) {
		var v model.Vacancy
		err := row.Scan(&v.ID, &v.Title, &v.Company, &v.Description, &v.SalaryMin,
			&v.SalaryMax, &v.Currency, &v.ExperienceMin, &v.City, &v.WorkFormat, &v.EmploymentType,
			&v.RequiredSkills, &v.PreferredSkills, &v.URL, &v.Source, &v.SourceCode)
		return v, err
	})
}

func (s Store) Cached(ctx context.Context, p model.Profile, key string, ids []int64) (map[int64]model.Evaluation, error) {
	rows, err := s.Pool.Query(ctx, `SELECT vacancy_id, details FROM vacancy_matches
		WHERE user_id = $1 AND cache_key = $2 AND vacancy_id = ANY($3::bigint[])`, p.UserID, key, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]model.Evaluation)
	for rows.Next() {
		var id int64
		var evaluation model.Evaluation
		if err := rows.Scan(&id, &evaluation); err != nil {
			return nil, err
		}
		result[id] = evaluation
	}
	return result, rows.Err()
}

func (s Store) SaveEvaluations(ctx context.Context, p model.Profile, key string, evaluations []model.Evaluation) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		// The row lock serializes cache writes with profile edits and cascading deletes.
		var revision int64
		err := tx.QueryRow(ctx, "SELECT revision FROM search_profiles WHERE user_id = $1 FOR SHARE", p.UserID).Scan(&revision)
		if err == pgx.ErrNoRows {
			return nil
		}
		if err != nil || revision != p.Revision {
			return err
		}
		for _, e := range evaluations {
			if _, err := tx.Exec(ctx, `INSERT INTO vacancy_matches
				(user_id, vacancy_id, cache_key, score, details) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT DO NOTHING`, p.UserID, e.VacancyID, key, *e.Score, e); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s Store) ClaimNotification(ctx context.Context, p model.Profile, vacancyID int64, status string) (bool, error) {
	result, err := s.Pool.Exec(ctx, `INSERT INTO notifications (user_id, vacancy_id, status)
		SELECT u.telegram_id, v.id, $3 FROM users u
		JOIN search_profiles p ON p.user_id = u.telegram_id
		JOIN vacancies v ON v.id = $2
		WHERE u.telegram_id = $1 AND u.subscribed_at = $4 AND p.revision = $5 AND v.collected_at > u.subscribed_at
		FOR SHARE OF u, p
		ON CONFLICT DO NOTHING`, p.UserID, vacancyID, status, p.SubscribedAt, p.Revision)
	return result.RowsAffected() == 1, err
}

func (s Store) FinishNotification(ctx context.Context, userID, vacancyID int64, sent bool) error {
	_, err := s.Pool.Exec(ctx, `UPDATE notifications SET
		status = CASE WHEN $3 THEN 'sent' ELSE 'failed' END,
		sent_at = CASE WHEN $3 THEN clock_timestamp() ELSE NULL END
		WHERE user_id = $1 AND vacancy_id = $2 AND status = 'reserved'`, userID, vacancyID, sent)
	return err
}
