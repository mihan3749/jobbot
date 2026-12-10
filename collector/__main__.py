import argparse
from datetime import datetime, timezone
import json
import logging
import os
from pathlib import Path
import signal
import threading
from urllib.error import HTTPError

import psycopg

from collector import storage
from collector.sources import demo, habr, hh, telegram

ADAPTERS = {"habr": habr.fetch, "hh": hh.fetch, "demo": demo.fetch}
PAGE_SIZES = {"hh": hh.MAX_PAGE_SIZE, "habr": habr.MAX_PAGE_SIZE}


def run_source(conn, source, settings, stop):
    started = datetime.now(timezone.utc)
    code, kind = source["code"], source["kind"]
    fetched = inserted = failed = 0
    error_kind = None
    storage.register(conn, source)

    def known_id(external_id):
        return storage.known(conn, code, external_id)

    def ignore_id(external_id):
        storage.ignore(conn, code, external_id)

    try:
        items = (telegram.fetch(source, known_id, ignore_id, settings) if kind == "telegram"
                 else ADAPTERS[kind](source, known_id))
        for vacancy in items:
            if stop.is_set():
                break
            fetched += 1
            if vacancy is None:
                failed += 1
                continue
            try:
                inserted += storage.save(conn, code, vacancy)
            except (psycopg.Error, ValueError) as error:
                failed += 1
                logging.warning("%s vacancy could not be saved (%s)", code, type(error).__name__)
    except Exception as error:
        error_kind = f"HTTP {error.code}" if isinstance(error, HTTPError) else type(error).__name__
        if isinstance(error, HTTPError):
            error.close()
    status = "success"
    if error_kind or failed:
        status = "partial" if fetched > failed else "error"
    conn.execute(
        """INSERT INTO collection_runs (source_code, status, fetched, inserted, failed, error_kind, started_at)
           VALUES (%s, %s, %s, %s, %s, %s, %s)""",
        (code, status, fetched, inserted, failed, error_kind, started),
    )
    logging.info("%s: %s, fetched=%d, inserted=%d, failed=%d%s",
                 code, status, fetched, inserted, failed, f", {error_kind}" if error_kind else "")
    return status


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--demo-extra", action="store_true")
    parser.add_argument("--source", help="запустить один настроенный источник")
    args = parser.parse_args()
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    logging.getLogger("telethon").setLevel(logging.CRITICAL)
    settings = json.loads(Path(os.getenv("JOBBOT_CONFIG") or "config/jobbot.json").read_text())
    mode = os.getenv("JOBBOT_MODE") or "live"
    if mode not in {"live", "demo", "demo-offline"}:
        parser.error("JOBBOT_MODE must be live, demo or demo-offline")
    if args.demo_extra and (mode == "live" or not args.once):
        parser.error("--demo-extra requires demo mode and --once")
    interval = settings["collection_interval_seconds"]
    if not isinstance(interval, int) or interval < 1:
        parser.error("invalid collection interval")
    sources = [dict(demo.SOURCE, extra=args.demo_extra)] if mode != "live" else [
        source for source in settings["sources"] if source["enabled"] or source["code"] == args.source
    ]
    if args.source:
        sources = [source for source in sources if source["code"] == args.source]
        if not sources:
            parser.error("unknown source")
    for source in sources:
        kind = source["kind"]
        if kind in PAGE_SIZES:
            per_page, pages = source.get("par_page"), source.get("page")
            if type(per_page) is not int or not 1 <= per_page <= PAGE_SIZES[kind]:
                parser.error(f"{source['code']}: par_page must be an integer from 1 to {PAGE_SIZES[kind]}")
            min_pages = 0 if kind == "hh" else 1
            if type(pages) is not int or pages < min_pages:
                parser.error(f"{source['code']}: page must be an integer at least {min_pages}")
        elif kind in {"telegram", "demo"}:
            limit = source.get("limit")
            if type(limit) is not int or not 1 <= limit <= 100:
                parser.error(f"{source['code']}: limit must be an integer from 1 to 100")
        else:
            parser.error(f"unknown source kind: {kind}")

    stop = threading.Event()
    signal.signal(signal.SIGINT, lambda *_: stop.set())
    signal.signal(signal.SIGTERM, lambda *_: stop.set())
    while not stop.is_set():
        statuses = []
        for source in sources:
            try:
                with psycopg.connect(os.getenv("DATABASE_URL", ""), autocommit=True, connect_timeout=8) as conn:
                    statuses.append(run_source(conn, source, settings, stop))
            except psycopg.Error as error:
                logging.error("%s: PostgreSQL unavailable (%s)", source["code"], type(error).__name__)
                statuses.append("error")
            if stop.is_set():
                break
        if args.once:
            return int(bool(statuses) and all(status == "error" for status in statuses))
        stop.wait(interval)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
