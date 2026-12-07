"""Интерактивная авторизация новой сессии Telethon."""
import os
from pathlib import Path

from telethon.sync import TelegramClient


def main():
    session = Path(os.getenv("TELEGRAM_SESSION") or "tg/account.session")
    session.parent.mkdir(parents=True, exist_ok=True)
    os.umask(0o077)
    with TelegramClient(str(session), int(os.environ["TELEGRAM_API_ID"]), os.environ["TELEGRAM_API_HASH"]):
        print("Сессия авторизована.")


if __name__ == "__main__":
    main()
