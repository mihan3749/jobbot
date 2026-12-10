import json
import logging
import re
from html.parser import HTMLParser
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urlsplit

from collector.http import request
from collector.vacancy import Vacancy, html_text

BASE = "https://career.habr.com"
MAX_PAGE_SIZE = 50


class VacancyPage(HTMLParser):
    def __init__(self):
        super().__init__()
        self.links = []
        self.blocks = []
        self.current = None

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        path = urlsplit(attrs.get("href") or "").path if tag == "a" else ""
        if re.fullmatch(r"/vacancies/\d+", path) and path not in self.links:
            self.links.append(path)
        if tag == "script" and attrs.get("type") == "application/ld+json":
            self.current = []

    def handle_data(self, data):
        if self.current is not None:
            self.current.append(data)

    def handle_endtag(self, tag):
        if tag == "script" and self.current is not None:
            self.blocks.append("".join(self.current))
            self.current = None


def parse(html):
    page = VacancyPage()
    page.feed(html)
    page.close()
    return page


def normalize(raw, path):
    location = raw.get("jobLocation") or {}
    if isinstance(location, list):
        location = location[0] if len(location) == 1 else {}
    address = as_object(as_object(location).get("address"))
    salary = as_object(raw.get("baseSalary"))
    amount = salary.get("value") or {}
    if not isinstance(amount, dict):
        amount = {"value": amount}
    description = html_text(raw.get("description"))
    skills = re.match(r"^Навыки:\s*(.+?)(?:\.\s*(?:Квалификация|Специализации):|\n|$)", description)
    experience = raw.get("experienceRequirements")
    months = experience.get("monthsOfExperience") if isinstance(experience, dict) else None
    years = months / 12 if isinstance(months, (int, float)) and not isinstance(months, bool) else None
    employment = raw.get("employmentType")
    return Vacancy(
        external_id=path.rsplit("/", 1)[1], url=BASE + path,
        title=raw["title"], company=as_object(raw.get("hiringOrganization")).get("name"),
        description=description, city=address.get("addressLocality"),
        salary_min=amount.get("minValue", amount.get("value")),
        salary_max=amount.get("maxValue", amount.get("value")), currency=salary.get("currency"),
        work_format="remote" if raw.get("jobLocationType") == "TELECOMMUTE" else None,
        employment_type=employment.lower() if isinstance(employment, str) else None,
        required_skills=skills[1].split(",") if skills else [],
        experience_min=years, published_at=raw.get("datePosted"),
    )


def as_object(value):
    return value if isinstance(value, dict) else {}


def vacancies(paths, known):
    for path in paths:
        if known(path.rsplit("/", 1)[1]):
            continue
        try:
            detail = parse(request(BASE + path))
            postings = (json.loads(block) for block in detail.blocks)
            posting = next(value for value in postings if isinstance(value, dict) and value.get("@type") == "JobPosting")
            yield normalize(posting, path)
        except (AttributeError, KeyError, StopIteration, TypeError, URLError, TimeoutError, ValueError) as error:
            reason = f"HTTP {error.code}" if isinstance(error, HTTPError) else type(error).__name__
            logging.warning("Habr vacancy unavailable (%s)", reason)
            yield None


def fetch(source, known):
    per_page = source["par_page"]
    args = {"per_page": per_page}
    if source.get("query"):
        args["q"] = source["query"]
    for page in range(1, source["page"] + 1):
        args["page"] = page
        try:
            listing = parse(request(f"{BASE}/vacancies?{urlencode(args)}"))
        except HTTPError as error:
            if page > 1 and error.code == 404:
                error.close()
                return
            raise
        if not listing.links and page == 1 and not source.get("query"):
            raise ValueError("vacancy links missing")
        yield from vacancies(listing.links[:per_page], known)
        if len(listing.links) < per_page:
            return
