from urllib.parse import quote

from collector.http import get_json
from collector.vacancy import Vacancy, html_text


def fetch(source, known):
    board = quote(source["board"], safe="")
    url = f"https://boards-api.greenhouse.io/v1/boards/{board}/jobs?content=true"
    jobs = get_json(url)["jobs"]
    candidates = [job for job in jobs if isinstance(job, dict) and job.get("internal_job_id") is not None]
    candidates.sort(key=lambda job: job.get("first_published") or job.get("updated_at") or "", reverse=True)
    if source.get("query"):
        candidates = [job for job in candidates if source["query"].casefold() in (job.get("title") or "").casefold()]
    for job in candidates[:source["limit"]]:
        try:
            external_id = str(job["id"])
            if known(external_id):
                continue
            location = (job.get("location") or {}).get("name") or ""
            remote = "remote" in location.casefold()
            yield Vacancy(
                external_id=external_id, url=job["absolute_url"], title=job["title"],
                company=job.get("company_name") or source["company"],
                description=html_text(job.get("content")), city=None if remote else location,
                work_format="remote" if remote else None,
                published_at=job.get("first_published"),
            )
        except (AttributeError, KeyError, TypeError, ValueError):
            yield None
