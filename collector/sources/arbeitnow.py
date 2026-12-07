from collector.http import get_json
from collector.vacancy import Vacancy, html_text


def fetch(source, known):
    jobs = get_json("https://www.arbeitnow.com/api/job-board-api")["data"]
    for job in jobs[:source["limit"]]:
        try:
            external_id = job["slug"]
            if known(external_id):
                continue
            if source.get("query") and source["query"].casefold() not in job["title"].casefold():
                continue
            yield Vacancy(
                external_id=external_id, url=job["url"], title=job["title"],
                company=job.get("company_name"), description=html_text(job.get("description")),
                city=job.get("location"), work_format="remote" if job.get("remote") is True else None,
                employment_type=next(iter(job.get("job_types") or []), None),
                published_at=job.get("created_at"),
            )
        except (AttributeError, KeyError, TypeError, ValueError):
            yield None
