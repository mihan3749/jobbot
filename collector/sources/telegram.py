import asyncio
import json
import logging
import os
from pathlib import Path
import re
from urllib.error import HTTPError

from collector.http import get_json
from collector.vacancy import Vacancy

PROMPT = Path(__file__).with_name("telegram_prompt.txt").read_text()
OPENROUTER = "https://openrouter.ai/api/v1/chat/completions"


async def collect_posts(source):
    from telethon import TelegramClient

    session = Path(os.getenv("TELEGRAM_SESSION") or "tg/account.session")
    if not session.is_file():
        raise ValueError("Telethon session file is missing")
    api_id = int(os.getenv("TELEGRAM_API_ID", "0"))
    api_hash = os.getenv("TELEGRAM_API_HASH")
    if not api_id or not api_hash:
        raise ValueError("Telethon API credentials are missing")

    client = TelegramClient(str(session), api_id, api_hash, timeout=8,
                            connection_retries=0, request_retries=0, flood_sleep_threshold=0)
    result = []
    try:
        await asyncio.wait_for(client.connect(), 12)
        if not await asyncio.wait_for(client.is_user_authorized(), 12):
            raise ValueError("Telethon session is unauthorized")
        for channel in source["channels"]:
            channel = channel.lstrip("@")
            if not re.fullmatch(r"[A-Za-z0-9_]{5,32}", channel):
                result.append(None)
                continue
            try:
                messages = await asyncio.wait_for(client.get_messages(channel, limit=source["limit"]), 12)
                result.extend((channel, message.id, message.date, message.raw_text)
                              for message in messages if message.raw_text)
            except Exception as error:
                logging.warning("Telegram channel failed (%s)", type(error).__name__)
                result.append(None)
    finally:
        await client.disconnect()
    return result


def extract(text, settings):
    key, model = os.getenv("OPENROUTER_API_KEY"), os.getenv("MODEL")
    if not key or not model:
        raise ValueError("OpenRouter configuration is missing")
    payload = {
        "model": model,
        "temperature": settings["llm_temperature"],
        "max_tokens": settings["llm_max_tokens"],
        "messages": [{"role": "system", "content": PROMPT}, {"role": "user", "content": text[:10_000]}],
    }
    if settings["llm_json_mode"]:
        payload["response_format"] = {"type": "json_object"}
    for attempt in range(2):
        try:
            data = get_json(OPENROUTER, headers={"Authorization": f"Bearer {key}"},
                            payload=payload, timeout=settings["llm_timeout_seconds"])
            content = data["choices"][0]["message"]["content"].strip()
            fenced = re.fullmatch(r"```(?:json)?\s*(.*?)\s*```", content, re.IGNORECASE | re.DOTALL)
            value = json.loads(fenced[1] if fenced else content)
            if not isinstance(value, dict) or not isinstance(value.get("is_vacancy"), bool):
                raise ValueError("invalid vacancy response")
            if not value["is_vacancy"]:
                return None
            if not isinstance(value.get("title"), str) or not value["title"].strip():
                raise ValueError("missing title")
            return value
        except HTTPError as error:
            if attempt or (error.code < 500 and error.code not in {408, 429}):
                raise
        except (AttributeError, IndexError, KeyError, OSError, TypeError, ValueError):
            if attempt:
                raise


def fetch(source, known, ignore, settings):
    for item in asyncio.run(collect_posts(source)):
        if item is None:
            yield None
            continue
        channel, post_id, published, description = item
        external_id = f"{channel.lower()}/{post_id}"
        if known(external_id):
            continue
        try:
            value = extract(description, settings)
            if value is None:
                ignore(external_id)
                continue
            fields = {key: value.get(key) for key in (
                "company", "city", "salary_min", "salary_max", "currency", "experience_min",
                "work_format", "employment_type", "required_skills", "preferred_skills",
            )}
            yield Vacancy(external_id, f"https://t.me/{channel}/{post_id}", value["title"],
                          description=description, published_at=published, **fields)
        except (AttributeError, KeyError, OSError, TypeError, ValueError) as error:
            logging.warning("Telegram post failed (%s)", type(error).__name__)
            yield None
