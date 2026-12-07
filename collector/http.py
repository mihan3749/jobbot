import json
from urllib.request import Request, urlopen

MAX_BODY = 16 * 1024 * 1024
AGENT = "JobBotCoursework/1.0"


def request(url, *, headers=None, payload=None, timeout=12):
    headers = {"User-Agent": AGENT, **(headers or {})}
    data = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(payload, ensure_ascii=False).encode()
    with urlopen(Request(url, data=data, headers=headers), timeout=timeout) as response:
        body = response.read(MAX_BODY + 1)
    if len(body) > MAX_BODY:
        raise ValueError("oversized HTTP response")
    return body.decode("utf-8")


def get_json(url, **kwargs):
    value = json.loads(request(url, **kwargs))
    if not isinstance(value, dict):
        raise ValueError("expected a JSON object")
    return value
