import os
import threading
import unittest
from unittest.mock import AsyncMock, Mock, patch

import psycopg

from collector import storage
from collector.__main__ import run_source
from collector.sources import habr, hh, telegram
from collector.vacancy import Vacancy, canonical_url


class CollectorTests(unittest.TestCase):
    def test_hh_fetch_and_normalize(self):
        row = {"id": "123", "name": "Go Developer", "alternate_url": "https://hh.ru/vacancy/123",
               "employer": {"name": "Example"}, "salary": {"from": 120000, "to": 160000, "currency": "RUR"},
               "experience": {"id": "between1And3"}, "work_format": [{"id": "REMOTE"}],
               "published_at": "2026-12-01T09:00:00+0300"}
        with patch("collector.sources.hh.get_json", side_effect=[
            {"items": [row]}, {"description": "<p>Go &amp; PostgreSQL</p>", "key_skills": [{"name": "Go"}]},
        ]) as api:
            vacancies = list(hh.fetch({"limit": 2, "query": "Go"}, lambda _: False))
        self.assertEqual(api.call_count, 2)
        self.assertIn("text=Go", api.call_args_list[0].args[0])
        vacancy, = vacancies
        self.assertEqual((vacancy.title, vacancy.currency, vacancy.experience_min, vacancy.work_format),
                         ("Go Developer", "RUB", 1, "remote"))
        self.assertEqual(vacancy.description, "Go & PostgreSQL")
        self.assertEqual(vacancy.required_skills, ["Go"])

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
            vacancy, = habr.fetch({"limit": 2}, lambda _: False)
        self.assertEqual(vacancy.url, "https://career.habr.com/vacancies/123")
        self.assertEqual(vacancy.work_format, "remote")
        self.assertIsNone(vacancy.city)
        self.assertIsNone(vacancy.salary_min)
        self.assertIsNone(vacancy.experience_min)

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
        a = {"code": code_a, "name": "A", "kind": "hh", "limit": 10}
        b = {"code": code_b, "name": "B", "kind": "greenhouse", "limit": 10}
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
            "greenhouse": lambda *_: iter((None, first)),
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
