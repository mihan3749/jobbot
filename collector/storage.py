from collector.vacancy import canonical_url


def register(conn, source):
    conn.execute(
        """INSERT INTO sources (code, name, kind) VALUES (%s, %s, %s)
           ON CONFLICT (code) DO UPDATE SET name = EXCLUDED.name, kind = EXCLUDED.kind""",
        (source["code"], source["name"], source["kind"]),
    )


def known(conn, code, external_id):
    return conn.execute(
        "SELECT 1 FROM vacancy_identities WHERE source_code = %s AND external_id = %s",
        (code, external_id),
    ).fetchone() is not None


def ignore(conn, code, external_id):
    conn.execute(
        """INSERT INTO vacancy_identities (source_code, external_id) VALUES (%s, %s)
           ON CONFLICT DO NOTHING""",
        (code, external_id),
    )


def save(conn, code, vacancy):
    with conn.transaction():
        conn.execute("SELECT pg_advisory_xact_lock(812034102)")
        if known(conn, code, vacancy.external_id):
            return False

        url = canonical_url(vacancy.url)
        content_hash = vacancy.content_hash
        found = conn.execute(
            """INSERT INTO vacancies
               (source_code, url, canonical_url, content_hash, title, company, description,
                salary_min, salary_max, currency, experience_min, city, work_format, employment_type,
                required_skills, preferred_skills, published_at)
               VALUES (%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s)
               ON CONFLICT DO NOTHING RETURNING id""",
            (code, vacancy.url, url, content_hash, vacancy.title, vacancy.company, vacancy.description,
             vacancy.salary_min, vacancy.salary_max, vacancy.currency, vacancy.experience_min,
             vacancy.city, vacancy.work_format, vacancy.employment_type, vacancy.required_skills,
             vacancy.preferred_skills, vacancy.published_at),
        ).fetchone()
        inserted = found is not None
        if not inserted:
            found = conn.execute(
                """SELECT id FROM vacancies WHERE canonical_url = %s OR content_hash = %s
                   ORDER BY (canonical_url = %s) DESC, id LIMIT 1""",
                (url, content_hash, url),
            ).fetchone()
        conn.execute(
            "INSERT INTO vacancy_identities (source_code, external_id, vacancy_id) VALUES (%s, %s, %s)",
            (code, vacancy.external_id, found[0]),
        )
        return inserted
