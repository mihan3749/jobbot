CREATE TABLE users (
    telegram_id bigint PRIMARY KEY CHECK (telegram_id > 0),
    subscribed_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE search_profiles (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    query_text text NOT NULL,
    criteria jsonb NOT NULL CHECK (jsonb_typeof(criteria) = 'object'),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE resumes (
    user_id bigint PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    profile jsonb NOT NULL CHECK (jsonb_typeof(profile) = 'object'),
    input_hash text NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE TABLE sources (
    code text PRIMARY KEY,
    name text NOT NULL,
    kind text NOT NULL
);

CREATE TABLE vacancies (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_code text NOT NULL REFERENCES sources,
    url text NOT NULL CHECK (url LIKE 'https://%' OR url LIKE 'http://%'),
    canonical_url text NOT NULL UNIQUE,
    content_hash text NOT NULL UNIQUE,
    title text NOT NULL CHECK (btrim(title) <> ''),
    company text,
    description text NOT NULL DEFAULT '',
    salary_min bigint CHECK (salary_min >= 0),
    salary_max bigint CHECK (salary_max >= 0),
    currency text,
    experience_min numeric(5,2) CHECK (experience_min >= 0),
    city text,
    work_format text CHECK (work_format IN ('remote', 'hybrid', 'onsite')),
    employment_type text,
    required_skills text[] NOT NULL DEFAULT '{}',
    preferred_skills text[] NOT NULL DEFAULT '{}',
    published_at timestamptz,
    collected_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    CHECK (salary_max IS NULL OR salary_min IS NULL OR salary_min <= salary_max)
);

CREATE TABLE vacancy_identities (
    source_code text NOT NULL REFERENCES sources,
    external_id text NOT NULL,
    vacancy_id bigint NOT NULL REFERENCES vacancies ON DELETE CASCADE,
    PRIMARY KEY (source_code, external_id)
);

CREATE TABLE vacancy_matches (
    user_id bigint NOT NULL REFERENCES search_profiles ON DELETE CASCADE,
    vacancy_id bigint NOT NULL REFERENCES vacancies ON DELETE CASCADE,
    cache_key text NOT NULL,
    score smallint NOT NULL CHECK (score BETWEEN 0 AND 100),
    details jsonb NOT NULL CHECK (jsonb_typeof(details) = 'object'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (user_id, vacancy_id, cache_key)
);

CREATE TABLE notifications (
    user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE,
    vacancy_id bigint NOT NULL REFERENCES vacancies ON DELETE CASCADE,
    status text NOT NULL CHECK (status IN ('skipped', 'reserved', 'sent', 'failed')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    sent_at timestamptz,
    PRIMARY KEY (user_id, vacancy_id),
    CHECK ((status = 'sent') = (sent_at IS NOT NULL))
);

CREATE TABLE collection_runs (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source_code text NOT NULL REFERENCES sources,
    status text NOT NULL CHECK (status IN ('success', 'partial', 'error')),
    fetched integer NOT NULL CHECK (fetched >= 0),
    inserted integer NOT NULL CHECK (inserted >= 0 AND inserted <= fetched),
    failed integer NOT NULL CHECK (failed >= 0 AND failed <= fetched),
    error_kind text,
    started_at timestamptz NOT NULL,
    finished_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

CREATE INDEX vacancies_collected_idx ON vacancies (collected_at DESC, id DESC);
CREATE INDEX vacancy_identities_vacancy_idx ON vacancy_identities (vacancy_id);
CREATE INDEX collection_runs_source_idx ON collection_runs (source_code, started_at DESC);
