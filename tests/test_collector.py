import os
import threading
import unittest
from email.message import Message
from io import BytesIO
from unittest.mock import AsyncMock, Mock, patch
from urllib.error import HTTPError
from urllib.parse import parse_qs, urlsplit

import psycopg

from collector import storage
from collector.__main__ import run_source
from collector.sources import habr, hh, telegram
from collector.vacancy import Vacancy, canonical_url


class CollectorTests(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch.object(hh, "_next_request", 0.0))

    def test_hh_fetch_and_normalize(self):
        row = {"id": "123", "name": "Go Developer", "alternate_url": "https://hh.ru/vacancy/123",
               "employer": {"name": "Example"}, "salary": {"from": 120000, "to": 160000, "currency": "RUR"},
               "experience": {"id": "between1And3"}, "work_format": [{"id": "REMOTE"}],
               "published_at": "2026-12-01T09:00:00+0300"}
        second = {**row, "id": "456"}
        with patch.object(hh, "get_json", side_effect=[
            {"items": [row], "pages": 2},
            {"description": "<p>Go &amp; PostgreSQL</p>", "key_skills": [{"name": "Go"}]},
            {"items": [second], "pages": 2},
        ]) as api, patch.object(hh, "sleep"):
            vacancies = list(hh.fetch({"par_page": 2, "page": 0, "query": "Go", "area": "113"},
                                      lambda vacancy_id: vacancy_id == "456"))
        self.assertEqual(api.call_count, 3)
        self.assertEqual(api.call_args_list[1].args[0], "https://api.hh.ru/vacancies/123")
        queries = [parse_qs(urlsplit(call.args[0]).query) for call in api.call_args_list[::2]]
        self.assertEqual(queries, [
            {"per_page": ["2"], "order_by": ["publication_time"], "text": ["Go"], "area": ["113"], "page": [page]}
            for page in ("0", "1")
        ])
        vacancy, = vacancies
        self.assertEqual((vacancy.title, vacancy.currency, vacancy.experience_min, vacancy.work_format),
                         ("Go Developer", "RUB", 1, "remote"))
        self.assertEqual(vacancy.description, "Go & PostgreSQL")
        self.assertEqual(vacancy.required_skills, ["Go"])

    def test_hh_stops_at_configured_pages_or_api_depth(self):
        listing = {"items": [{"id": "1"}], "pages": 200}
        for pages, expected in ((3, 3), (0, 20), (30, 20)):
            with self.subTest(pages=pages), patch.object(hh, "sleep"), \
                 patch.object(hh, "get_json", return_value=listing) as api:
                self.assertEqual(list(hh.fetch({"par_page": 100, "page": pages}, lambda _: True)), [])
            self.assertEqual(api.call_count, expected)

    def test_hh_only_waits_remaining_time_and_honors_retry_after(self):
        clock = 0.0
        headers = Message()
        headers["Retry-After"] = "2"
        started = []

        def sleep(seconds):
            nonlocal clock
            clock += seconds

        def respond(url, **_):
            nonlocal clock
            started.append(clock)
            if len(started) == 1:
                clock += 0.25
                return {"items": [{"id": "1", "name": "Go", "alternate_url": "https://hh.ru/vacancy/1"}], "pages": 2}
            if len(started) == 2:
                raise HTTPError(url, 429, "Too Many Requests", headers, BytesIO())
            if len(started) == 3:
                clock += 0.1
                return {}
            return {"items": [], "pages": 2}

        with patch.object(hh, "monotonic", side_effect=lambda: clock), \
             patch.object(hh, "sleep", side_effect=sleep) as wait, \
             patch.object(hh, "get_json", side_effect=respond) as api:
            vacancy, = hh.fetch({"par_page": 10, "page": 2}, lambda _: False)
        self.assertEqual(vacancy.external_id, "1")
        self.assertEqual(api.call_args_list[1].args, api.call_args_list[2].args)
        self.assertEqual(started, [0.0, 0.25, 2.25, 2.45])
        self.assertEqual(wait.call_count, 2)

    def test_hh_stops_on_repeated_rate_limit_or_forbidden_detail(self):
        listing = {"items": [{"id": "1"}], "pages": 2}
        url = f"{hh.BASE}/vacancies/1"
        for status, detail_requests in ((429, 2), (403, 1)):
            error = HTTPError(url, status, "Denied", None, BytesIO())
            with self.subTest(status=status), patch.object(hh, "sleep"), \
                 patch.object(hh, "get_json", side_effect=[listing] + [error] * detail_requests) as api:
                with self.assertRaises(HTTPError):
                    list(hh.fetch({"par_page": 1, "page": 0}, lambda _: False))
            self.assertEqual(api.call_count, 1 + detail_requests)

    def test_hh_shares_request_spacing_and_cooldown_across_queries(self):
        source = {"par_page": 10, "page": 1}
        headers = Message()
        headers["Retry-After"] = "30"
        limited = HTTPError(hh.BASE, 429, "Too Many Requests", headers, BytesIO())
        with patch.object(hh, "monotonic", return_value=0.0), patch.object(hh, "sleep") as wait, \
             patch.object(hh, "get_json", side_effect=[{"items": []}, limited]) as api:
            self.assertEqual(list(hh.fetch({**source, "query": "Go"}, lambda _: False)), [])
            with self.assertRaises(HTTPError):
                list(hh.fetch({**source, "query": "Python"}, lambda _: False))
            with self.assertRaises(TimeoutError):
                list(hh.fetch({**source, "query": "Java"}, lambda _: False))
        wait.assert_called_once_with(hh.REQUEST_INTERVAL)
        self.assertEqual(api.call_count, 2)

    def test_habr_keeps_missing_fields(self):
        listing = '<a href="/vacancies/123?source=list">Go</a>'
        detail = (
            '<script type="application/ld+json">'
            '{"@type":"JobPosting","title":"Go","description":"<p>Навыки: Go, SQL.</p>",'
            '"hiringOrganization":{"name":"Example"},"jobLocationType":"TELECOMMUTE",'
            '"jobLocation":[{"address":"Новосибирск"}]}'
            '</script>'
        )
        with patch("collector.sources.habr.request", side_effect=[listing, detail]):
            vacancy, = habr.fetch({"par_page": 2, "page": 1}, lambda _: False)
        self.assertEqual(vacancy.url, "https://career.habr.com/vacancies/123")
        self.assertEqual(vacancy.work_format, "remote")
        self.assertIsNone(vacancy.city)
        self.assertIsNone(vacancy.salary_min)
        self.assertIsNone(vacancy.experience_min)

    def test_habr_sends_page_size_and_stops_when_catalog_ends(self):
        missing = HTTPError(habr.BASE, 404, "Not Found", None, None)
        with patch.object(habr, "request", side_effect=[
            '<a href="/vacancies/123">Go</a>', '<a href="/vacancies/456">Python</a>', missing,
        ]) as api:
            self.assertEqual(list(habr.fetch({"par_page": 1, "page": 4, "query": "Go Python"}, lambda _: True)), [])
        queries = [parse_qs(urlsplit(call.args[0]).query) for call in api.call_args_list]
        self.assertEqual(queries, [{"per_page": ["1"], "q": ["Go Python"], "page": [page]}
                                   for page in ("1", "2", "3")])

    def test_url_and_content_normalization(self):
        self.assertEqual(canonical_url("https://EXAMPLE.COM:443/job/?b=2&utm_source=a&a=1#top"),
                         "https://example.com/job?a=1&b=2")
        first = Vacancy("a", "https://example.com/1", "GO Developer", "Example", "One\n two")
        second = Vacancy("b", "https://example.com/2", "go developer", "example", "one two")
        self.assertEqual(first.content_hash, second.content_hash)
        self.assertNotEqual(first.content_hash, Vacancy("c", "https://example.com/3", first.title).content_hash)

    def test_telegram_skips_previously_classified_posts(self):
        posts = [("devjobs", 1, None, "Объявление"), ("devjobs", 2, None, "Новости")]
        ignore = Mock()
        with patch.object(telegram, "collect_posts", new=AsyncMock(return_value=posts)), \
             patch.object(telegram, "extract", return_value=None) as extract:
            incoming = list(telegram.fetch({}, lambda post: post == "devjobs/1", ignore, {}))
        self.assertEqual(incoming, [])
        extract.assert_called_once_with("Новости", {})
        ignore.assert_called_once_with("devjobs/2")

    def test_telegram_extraction_leaves_token_budget_to_openrouter(self):
        settings = {"llm_temperature": 0, "llm_timeout_seconds": 25, "llm_json_mode": False}
        response = {"choices": [{"message": {"content": '{"is_vacancy": false}'}}]}
        with patch.dict(os.environ, {"OPENROUTER_API_KEY": "fake", "MODEL": "fake"}), \
             patch.object(telegram, "get_json", return_value=response) as api:
            self.assertIsNone(telegram.extract("Новости", settings))
        self.assertNotIn("max_tokens", api.call_args.kwargs["payload"])


@unittest.skipUnless(os.getenv("JOBBOT_TEST_DATABASE"), "requires JOBBOT_TEST_DATABASE")
class CollectorDatabaseTests(unittest.TestCase):
    def setUp(self):
        self.conn = psycopg.connect(os.environ["JOBBOT_TEST_DATABASE"], autocommit=True)
        self.addCleanup(self.conn.close)

    def test_duplicates_and_source_isolation(self):
        from uuid import uuid4

        code_a, code_b = "test-" + uuid4().hex, "test-" + uuid4().hex
        a = {"code": code_a, "name": "A", "kind": "hh", "par_page": 10, "page": 0}
        b = {"code": code_b, "name": "B", "kind": "habr", "par_page": 10, "page": 1}
        self.addCleanup(self.conn.execute, "DELETE FROM sources WHERE code IN (%s, %s)", (code_a, code_b))
        self.addCleanup(self.conn.execute, "DELETE FROM vacancy_identities WHERE source_code IN (%s, %s)", (code_a, code_b))
        self.addCleanup(self.conn.execute, "DELETE FROM collection_runs WHERE source_code IN (%s, %s)", (code_a, code_b))
        self.addCleanup(self.conn.execute, "DELETE FROM vacancies WHERE source_code IN (%s, %s)", (code_a, code_b))
        first = Vacancy("one", f"https://example.com/{code_a}", "Go Developer", "company", code_a)
        same_url = Vacancy("two", first.url + "?utm_source=abc", "Renamed", description="different")
        same_hash = Vacancy("three", f"https://example.com/{code_b}", "GO developer", "Company", code_a)
        repeated_id = Vacancy("one", f"https://example.com/{code_a}/replacement", "Renamed")
        with patch.dict("collector.__main__.ADAPTERS", {
            "hh": lambda *_: (_ for _ in ()).throw(TimeoutError()),
            "habr": lambda *_: iter((None, first)),
        }):
            self.assertEqual(run_source(self.conn, a, {}, threading.Event()), "error")
            self.assertEqual(run_source(self.conn, b, {}, threading.Event()), "partial")

        self.assertFalse(storage.save(self.conn, code_a, same_url))
        self.assertFalse(storage.save(self.conn, code_a, same_hash))
        self.assertFalse(storage.save(self.conn, code_b, repeated_id))
        total, unique = self.conn.execute(
            "SELECT count(*), count(DISTINCT vacancy_id) FROM vacancy_identities WHERE source_code IN (%s, %s)",
            (code_a, code_b),
        ).fetchone()
        self.assertEqual((total, unique), (3, 1))
        storage.ignore(self.conn, code_b, "classified")
        self.assertTrue(storage.known(self.conn, code_b, "classified"))
        status = self.conn.execute(
            "SELECT vacancy_id FROM vacancy_identities WHERE source_code = %s AND external_id = 'classified'",
            (code_b,),
        ).fetchone()
        self.assertEqual(status, (None,))


if __name__ == "__main__":
    unittest.main()
