import logging
import os
from urllib.parse import urlencode
from urllib.error import HTTPError, URLError

from collector.http import AGENT, get_json
from collector.vacancy import Vacancy, html_text

BASE = "https://api.hh.ru"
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


def fetch(source, known):
    agent = os.getenv("HH_USER_AGENT") or AGENT
    headers = {"User-Agent": agent, "HH-User-Agent": agent}
    if token := os.getenv("HH_ACCESS_TOKEN"):
        headers["Authorization"] = "Bearer " + token
    args = {"per_page": source["limit"], "order_by": "publication_time"}
    for config_key, api_key in (("query", "text"), ("area", "area")):
        if source.get(config_key):
            args[api_key] = source[config_key]
    data = get_json(f"{BASE}/vacancies?{urlencode(args)}", headers=headers)
    for raw in data["items"]:
        try:
            external_id = str(raw["id"])
            if not external_id.isdigit():
                raise ValueError("invalid HH ID")
            if known(external_id):
                continue
            try:
                detail = get_json(f"{BASE}/vacancies/{external_id}", headers=headers)
            except (HTTPError, URLError, TimeoutError, ValueError) as error:
                logging.warning("hh detail unavailable (%s); using listing data", type(error).__name__)
                detail = {}
            yield normalize({**raw, **detail})
        except (AttributeError, KeyError, TypeError, ValueError):
            yield None
