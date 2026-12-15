"""Require a successful CI push on main for the exact release commit."""
from http.client import IncompleteRead
import json
import os
import time
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen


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
        try:
            runs = read_runs(request, min(30, remaining))
        except (OSError, IncompleteRead, ValueError) as error:
            if isinstance(error, HTTPError):
                error.close()
                if error.code not in (408, 429) and not 500 <= error.code < 600:
                    print(f"::error::GitHub отказал в чтении CI для {sha}: HTTP {error.code}.")
                    return 1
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
        time.sleep(max(0, min(20, deadline - time.monotonic())))
    print(f"::error::Не дождались успешного CI для {sha} за 75 минут.")
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
