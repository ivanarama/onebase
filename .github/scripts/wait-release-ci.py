"""Require a successful CI push on main for the exact release commit."""
from http.client import IncompleteRead
import json
import math
import os
import time
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

POLL_SECONDS = 20
# A rate limit without a usable retry-after or x-ratelimit-reset: GitHub docs
# say to wait at least one minute before retrying.
LIMIT_FALLBACK_SECONDS = 60


def header_int(headers, name):
    try:
        return int(headers.get(name, "").strip())
    except ValueError:
        return None


def rate_limit_wait(error):
    """Seconds GitHub asks to wait, or None when the error is not a rate limit.

    GitHub reports the primary and the secondary rate limit as HTTP 403 or 429
    with retry-after, x-ratelimit-remaining: 0 or a "rate limit" message. Every
    API response carries x-ratelimit-remaining, so only zero means the limit.
    """
    if error.code not in (403, 429):
        return None
    headers = error.headers or {}
    if "retry-after" in headers:
        retry_after = header_int(headers, "retry-after")
        return LIMIT_FALLBACK_SECONDS if retry_after is None else retry_after
    if header_int(headers, "x-ratelimit-remaining") == 0:
        reset = header_int(headers, "x-ratelimit-reset")
        return LIMIT_FALLBACK_SECONDS if reset is None else reset - time.time()
    try:
        message = error.read(65536)
    except (OSError, IncompleteRead):
        message = b""
    return LIMIT_FALLBACK_SECONDS if b"rate limit" in message.lower() else None


def read_runs(request, timeout):
    with urlopen(request, timeout=timeout) as response:
        data = json.load(response)
    runs = data.get("workflow_runs") if isinstance(data, dict) else None
    if not isinstance(runs, list) or not all(isinstance(run, dict) and run.get("status") for run in runs):
        raise ValueError("в ответе GitHub отсутствует корректный список workflow_runs")
    return runs


def main():
    sha, repo = os.environ["SHA"], os.environ["REPO"]
    query = urlencode({"head_sha": sha, "branch": "main", "event": "push", "per_page": 100})
    request = Request(f"{os.environ['GITHUB_API_URL']}/repos/{repo}/actions/workflows/ci.yml/runs?{query}")
    request.add_unredirected_header("Authorization", f"Bearer {os.environ['GH_TOKEN']}")
    deadline = time.monotonic() + 75 * 60
    errors = 0
    while (remaining := deadline - time.monotonic()) > 0:
        pause = POLL_SECONDS
        try:
            runs = read_runs(request, min(30, remaining))
        except (OSError, IncompleteRead, ValueError) as error:
            limit = None
            if isinstance(error, HTTPError):
                try:
                    limit = rate_limit_wait(error)
                finally:
                    error.close()
                if limit is None and error.code not in (408, 429) and not 500 <= error.code < 600:
                    print(f"::error::GitHub отказал в чтении CI для {sha}: HTTP {error.code}.")
                    return 1
            if limit is not None:
                # A rate limit is GitHub's answer "retry later", not a lost poll:
                # it does not count toward three consecutive failures.
                pause = max(POLL_SECONDS, math.ceil(limit))
                if pause >= deadline - time.monotonic():
                    print(f"::error::GitHub ограничил частоту запросов (HTTP {error.code}): повторить опрос CI "
                          f"для {sha} можно только через {pause} с, позже срока ожидания в 75 минут.")
                    return 1
                print(f"::warning::GitHub ограничил частоту запросов (HTTP {error.code}): "
                      f"повторю опрос CI для {sha} через {pause} с.")
            else:
                errors += 1
                if errors == 3:
                    print(f"::error::Три опроса CI для {sha} подряд не дали ответа: {error}")
                    return 1
                print(f"::warning::Не удалось прочитать CI для {sha} (попытка {errors}/3): {error}")
        else:
            if time.monotonic() >= deadline:
                break
            errors = 0
            matching = [run for run in runs if run.get("head_sha") == sha
                        and run.get("head_branch") == "main" and run.get("event") == "push"]
            if any(run["status"] == "completed" and run.get("conclusion") == "success" for run in matching):
                print(f"CI зелёный для {sha}: найден успешный прогон push@main.")
                return 0
            if runs and not matching:
                print(f"::error::GitHub вернул прогоны CI, не соответствующие push@main для {sha}.")
                return 1
            active = sum(run["status"] != "completed" for run in matching)
            if matching and not active:
                print(f"::error::Все прогоны CI push@main для {sha} завершились без успеха.")
                return 1
            print(f"Жду успешный CI push@main для {sha} ({active} активных, {len(matching)} найдено)...")
        time.sleep(max(0, min(pause, deadline - time.monotonic())))
    print(f"::error::Не дождались успешного CI для {sha} за 75 минут.")
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
