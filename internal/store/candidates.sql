SELECT v.id, v.title, v.company, v.description, v.salary_min, v.salary_max, v.currency,
       v.experience_min::double precision, v.city, v.work_format, v.employment_type,
       v.required_skills, v.preferred_skills, v.url, s.name, s.code
FROM vacancies v JOIN sources s ON s.code = v.source_code
WHERE (s.kind = 'demo') = $4::boolean
  AND (NOT $2::boolean OR (
        v.collected_at > $3::timestamptz AND NOT EXISTS (
          SELECT 1 FROM notifications n WHERE n.user_id = $1 AND n.vacancy_id = v.id
        )
      ))
  AND (COALESCE(cardinality($5::text[]), 0) = 0 OR EXISTS (
        SELECT 1 FROM unnest($5::text[]) AS term
        WHERE strpos(lower(v.title COLLATE "und-x-icu"), lower(term COLLATE "und-x-icu")) > 0
          OR (char_length(term) > 2 AND strpos(lower(left(v.description, 2500) COLLATE "und-x-icu"),
                                             lower(term COLLATE "und-x-icu")) > 0)
      ))
  AND ($6::bigint IS NULL OR NULLIF($7::text, '') IS NULL OR v.currency IS DISTINCT FROM $7
       OR COALESCE(v.salary_max, v.salary_min) IS NULL OR COALESCE(v.salary_max, v.salary_min) >= $6)
  AND (COALESCE(cardinality($8::text[]), 0) = 0 OR v.city IS NULL OR EXISTS (
        SELECT 1 FROM unnest($8::text[]) AS city
        WHERE lower(v.city COLLATE "und-x-icu") = lower(city COLLATE "und-x-icu")
      ))
  AND (COALESCE(cardinality($9::text[]), 0) = 0 OR v.work_format IS NULL OR v.work_format = ANY($9))
  AND ($10::double precision IS NULL OR v.experience_min IS NULL OR v.experience_min <= $10)
  AND (COALESCE(cardinality($11::text[]), 0) = 0 OR cardinality(v.required_skills) = 0 OR EXISTS (
        SELECT 1 FROM unnest($11::text[]) AS requested
        JOIN unnest(v.required_skills || v.preferred_skills) AS offered
          ON replace(lower(requested COLLATE "und-x-icu"), 'golang', 'go') =
             replace(lower(offered COLLATE "und-x-icu"), 'golang', 'go')
      ))
ORDER BY CASE WHEN $2 THEN v.collected_at END ASC,
         CASE WHEN NOT $2 THEN COALESCE(v.published_at, v.collected_at) END DESC,
         v.id DESC
LIMIT $12;
