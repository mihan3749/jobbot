import json
from pathlib import Path

from collector.vacancy import Vacancy

SOURCE = {"code": "demo", "name": "Демонстрационные вакансии", "kind": "demo", "limit": 25}


def fetch(source, known):
    rows = json.loads(Path(__file__).with_name("demo.json").read_text())
    if source.get("extra"):
        rows = [row for row in rows if row.get("extra")]
    else:
        rows = [row for row in rows if not row.get("extra")]
    for row in rows:
        row.pop("extra", None)
        if not known(row["external_id"]):
            yield Vacancy(**row)
