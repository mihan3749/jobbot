from dataclasses import dataclass, field
from datetime import datetime, timezone
from hashlib import sha256
from html import unescape
from html.parser import HTMLParser
import json
import math
import re
import unicodedata
from urllib.parse import parse_qsl, urlencode, urlsplit, urlunsplit


class TextParser(HTMLParser):
    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.parts = []
        self.hidden = 0

    def handle_starttag(self, tag, attrs):
        if tag in {"script", "style"}:
            self.hidden += 1
        if tag in {"p", "br", "ul", "ol", "li", "div", "tr", "h2", "h3", "h4"}:
            self.parts.append("\n")

    def handle_endtag(self, tag):
        if tag in {"script", "style"} and self.hidden:
            self.hidden -= 1
        if tag in {"p", "li", "div", "h2", "h3", "h4"}:
            self.parts.append("\n")

    def handle_data(self, data):
        if not self.hidden:
            self.parts.append(data)


def html_text(value):
    parser = TextParser()
    parser.feed(unescape(value or ""))
    parser.close()
    return "\n".join(line.strip() for line in "".join(parser.parts).splitlines() if line.strip())


def clean(value, limit=300):
    if not isinstance(value, str):
        return None
    return value.replace("\x00", "").strip()[:limit] or None


def strings(values):
    if not isinstance(values, list):
        return []
    return list(dict.fromkeys(value for item in values if (value := clean(item, 120))))[:40]


def number(value, maximum, *, integer=False):
    if isinstance(value, bool) or not isinstance(value, (float, int)):
        return None
    if not math.isfinite(value) or not 0 <= value <= maximum:
        return None
    return int(value) if integer else round(value, 2)


def date(value):
    if isinstance(value, (int, float)) and not isinstance(value, bool):
        try:
            return datetime.fromtimestamp(value, tz=timezone.utc)
        except (ValueError, OverflowError, OSError):
            return None
    if isinstance(value, datetime):
        return value if value.tzinfo else value.replace(tzinfo=timezone.utc)
    if isinstance(value, str):
        try:
            return date(datetime.fromisoformat(value))
        except ValueError:
            return None
    return None


def canonical_url(url):
    parts = urlsplit(url)
    if parts.scheme.lower() not in {"http", "https"} or not parts.hostname or parts.username or parts.password:
        raise ValueError("invalid vacancy URL")
    if any(c.isspace() or ord(c) < 32 for c in url):
        raise ValueError("invalid characters in vacancy URL")
    scheme = parts.scheme.lower()
    host = parts.netloc.lower()
    if (scheme, parts.port) in {("http", 80), ("https", 443)}:
        host = host.rsplit(":", 1)[0]
    query = sorted((key, value) for key, value in parse_qsl(parts.query, keep_blank_values=True)
                   if not key.lower().startswith("utm_") and key.lower() not in {"fbclid", "gclid", "gh_src"})
    return urlunsplit((scheme, host, parts.path.rstrip("/") or "/", urlencode(query), ""))


def normalized(value):
    return " ".join(unicodedata.normalize("NFKC", value or "").casefold().split())


@dataclass
class Vacancy:
    external_id: str
    url: str
    title: str
    company: str | None = None
    description: str = ""
    salary_min: int | None = None
    salary_max: int | None = None
    currency: str | None = None
    experience_min: float | None = None
    city: str | None = None
    work_format: str | None = None
    employment_type: str | None = None
    required_skills: list[str] = field(default_factory=list)
    preferred_skills: list[str] = field(default_factory=list)
    published_at: datetime | None = None

    def __post_init__(self):
        self.external_id = clean(self.external_id)
        self.title = clean(self.title)
        self.url = clean(self.url, 1800)
        if not self.external_id or not self.title or not self.url:
            raise ValueError("vacancy ID, title and URL are required")
        canonical_url(self.url)
        self.description = clean(self.description, 40_000) or ""
        self.company = clean(self.company)
        self.city = clean(self.city)
        self.employment_type = clean(self.employment_type, 100)
        self.work_format = self.work_format if self.work_format in ("remote", "hybrid", "onsite") else None
        self.currency = (clean(self.currency, 12) or "").upper()
        if self.currency == "RUR":
            self.currency = "RUB"
        if not re.fullmatch(r"[A-Z]{3}", self.currency):
            self.currency = None
        self.salary_min = number(self.salary_min, 1_000_000_000, integer=True)
        self.salary_max = number(self.salary_max, 1_000_000_000, integer=True)
        if self.salary_min is not None and self.salary_max is not None and self.salary_min > self.salary_max:
            self.salary_min, self.salary_max = self.salary_max, self.salary_min
        self.experience_min = number(self.experience_min, 80)
        self.required_skills = strings(self.required_skills)
        self.preferred_skills = strings(self.preferred_skills)
        self.published_at = date(self.published_at)

    @property
    def content_hash(self):
        content = [normalized(value) for value in (self.title, self.company, self.description)]
        if not content[1] or not content[2]:
            content.append(canonical_url(self.url))
        return sha256(json.dumps(content, ensure_ascii=False).encode()).hexdigest()
