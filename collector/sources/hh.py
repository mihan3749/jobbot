from email.utils import parsedate_to_datetime
import logging
import os
from time import monotonic, sleep, time
from urllib.parse import urlencode
from urllib.error import HTTPError, URLError

from collector.http import AGENT, get_json
from collector.vacancy import Vacancy, html_text

BASE = "https://api.hh.ru"
MAX_PAGE_SIZE = 100
MAX_SEARCH_RESULTS = 2000
REQUEST_INTERVAL = 0.2
MAX_RETRY_WAIT = 12
_next_request = 0.0
EXPERIENCE = {"noExperience": 0, "between1And3": 1, "between3And6": 3, "moreThan6": 6}
FORMATS = {"REMOTE": "remote", "HYBRID": "hybrid", "ON_SITE": "onsite", "OFFICE": "onsite",
           "remote": "remote", "flexible": None, "fullDay": None}
EMPLOYMENT = {"FULL": "full_time", "PART": "part_time", "PROJECT": "contract",
              "full": "full_time", "part": "part_time", "project": "contract"}


def normalize(raw):
    salary = raw.get("salary_range") or raw.get("salary") or {}
    formats = raw.get("work_format") or []
    work_format = FORMATS.get(formats[0].get("id")) if len(formats) == 1 else None
    if not formats:
        work_format = FORMATS.get((raw.get("schedule") or {}).get("id"))
    address = raw.get("address") or {}
    snippet = raw.get("snippet") or {}
    description = raw.get("description") or " ".join(
        text for key in ("requirement", "responsibility") if (text := snippet.get(key))
    )
    employment = (raw.get("employment_form") or raw.get("employment") or {}).get("id")
    return Vacancy(
        external_id=str(raw["id"]), url=raw["alternate_url"], title=raw["name"],
        company=(raw.get("employer") or {}).get("name"), description=html_text(description),
        salary_min=salary.get("from"), salary_max=salary.get("to"), currency=salary.get("currency"),
        experience_min=EXPERIENCE.get((raw.get("experience") or {}).get("id")),
        city=address.get("city") or (raw.get("area") or {}).get("name"),
        work_format=work_format, employment_type=EMPLOYMENT.get(employment),
        required_skills=[item.get("name") for item in (raw.get("key_skills") or [])],
        published_at=raw.get("published_at"),
    )


def retry_after(headers):
    value = headers.get("Retry-After", "").strip() if headers else ""
    if value.isascii() and value.isdecimal():
        return int(value)
    if value:
        try:
            return max(0, parsedate_to_datetime(value).timestamp() - time())
        except (OverflowError, OSError, ValueError):
            pass
    return 1


def request_json(url, headers):
    global _next_request
    for attempt in range(2):
        remaining = _next_request - monotonic()
        if remaining > MAX_RETRY_WAIT:
            raise TimeoutError("HeadHunter retry interval has not elapsed")
        if remaining > 0:
            sleep(remaining)
        _next_request = monotonic() + REQUEST_INTERVAL
        try:
            return get_json(url, headers=headers)
        except HTTPError as error:
            if error.code != 429:
                raise
            delay = retry_after(error.headers)
            _next_request = max(_next_request, monotonic() + delay)
            if attempt or delay > MAX_RETRY_WAIT:
                raise
            error.close()


def vacancies(rows, known, headers):
    for raw in rows:
        try:
            external_id = str(raw["id"])
            if not external_id.isdigit():
                raise ValueError("invalid HH ID")
            if known(external_id):
                continue
            try:
                detail = request_json(f"{BASE}/vacancies/{external_id}", headers)
            except (URLError, TimeoutError, ValueError) as error:
                if isinstance(error, HTTPError) and error.code in {401, 403, 429}:
                    raise
                if isinstance(error, HTTPError):
                    error.close()
                logging.warning("hh detail unavailable (%s); using listing data", type(error).__name__)
                detail = {}
            yield normalize({**raw, **detail})
        except (AttributeError, KeyError, TypeError, ValueError):
            yield None


def fetch(source, known):
    agent = os.getenv("HH_USER_AGENT") or AGENT
    headers = {"User-Agent": agent, "HH-User-Agent": agent}
    if token := os.getenv("HH_ACCESS_TOKEN"):
        headers["Authorization"] = "Bearer " + token

    per_page = source["par_page"]
    depth = (MAX_SEARCH_RESULTS + per_page - 1) // per_page
    page_count = min(source["page"] or depth, depth)
    args = {"per_page": per_page, "order_by": "publication_time"}
    for config_key, api_key in (("query", "text"), ("area", "area")):
        if source.get(config_key):
            args[api_key] = source[config_key]
    for page in range(page_count):
        args["page"] = page
        data = request_json(f"{BASE}/vacancies?{urlencode(args)}", headers)
        rows = data["items"]
        if not rows:
            return
        remaining = MAX_SEARCH_RESULTS - page * per_page
        yield from vacancies(rows[:min(per_page, remaining)], known, headers)
        if page + 1 >= data["pages"]:
            return
