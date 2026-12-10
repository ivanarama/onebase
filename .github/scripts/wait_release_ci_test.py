"""Run the same polling entry point as Release with offline GitHub responses."""
import contextlib
from http.client import HTTPMessage, IncompleteRead
import io
import itertools
import json
import os
from pathlib import Path
import runpy
import unittest
from unittest.mock import patch
from urllib.error import HTTPError, URLError
from urllib.parse import parse_qs, urlsplit


SCRIPT = Path(__file__).with_name("wait-release-ci.py")
SHA = "a" * 40
SUCCESS = {"head_sha": SHA, "head_branch": "main", "event": "push", "status": "completed", "conclusion": "success"}
ACTIVE = dict(SUCCESS, status="in_progress", conclusion=None)
NOW = 1_700_000_000


def page(*runs):
    return json.dumps({"workflow_runs": runs}).encode()


def http_error(code, body=b"", **headers):
    """HTTP error as urllib raises it: case-insensitive headers and a readable body."""
    message = HTTPMessage()
    for name, value in headers.items():
        message[name.replace("_", "-")] = str(value)
    return HTTPError("url", code, "error", message, io.BytesIO(body))


class ReleaseCITest(unittest.TestCase):
    def poll(self, responses, max_pause=20):
        elapsed, calls = 0, 0
        responses = iter(responses)

        def sleep(seconds):
            nonlocal elapsed
            self.assertGreater(seconds, 0)
            self.assertLessEqual(seconds, max_pause)
            elapsed += seconds

        def get(request, timeout):
            nonlocal calls
            calls += 1
            url = urlsplit(request.full_url)
            self.assertEqual((url.scheme, url.netloc, url.path),
                             ("https", "api.example", "/repos/owner/repo/actions/workflows/ci.yml/runs"))
            self.assertEqual(parse_qs(url.query), {"head_sha": [SHA], "branch": ["main"], "event": ["push"], "per_page": ["100"]})
            self.assertGreater(timeout, 0)
            self.assertLessEqual(timeout, min(30, 4500 - elapsed))
            result = next(responses)
            if isinstance(result, Exception):
                raise result
            return io.BytesIO(result)

        env = {"SHA": SHA, "REPO": "owner/repo", "GH_TOKEN": "fixture", "GITHUB_API_URL": "https://api.example"}
        output = io.StringIO()
        with patch.dict(os.environ, env), patch("urllib.request.urlopen", get), \
                patch("time.monotonic", lambda: elapsed), patch("time.time", lambda: NOW + elapsed), \
                patch("time.sleep", sleep), contextlib.redirect_stdout(output):
            with self.assertRaises(SystemExit) as stopped:
                runpy.run_path(str(SCRIPT), run_name="__main__")
        return stopped.exception.code, calls, elapsed, output.getvalue()

    def test_transient_read_recovers_and_checks_the_exact_commit(self):
        for error in (b'{"workflow_runs": [', HTTPError("url", 502, "Bad Gateway", {}, None),
                      URLError("connection reset"), IncompleteRead(b"{", 16)):
            with self.subTest(error=error):
                code, calls, elapsed, log = self.poll([page(ACTIVE), error, page(SUCCESS)])
                self.assertEqual((code, calls, elapsed), (0, 3, 40))
                self.assertIn("::warning::", log)

    def test_consecutive_error_limit_resets_after_a_valid_poll(self):
        invalid = b""
        self.assertEqual(self.poll([invalid, invalid, page(), invalid, invalid, page(SUCCESS)])[:3], (0, 6, 100))
        code, calls, elapsed, log = self.poll([invalid, invalid, invalid, page(SUCCESS)])
        self.assertEqual((code, calls, elapsed), (1, 3, 40))
        self.assertIn("::error::", log)

    def test_red_ci_or_wrong_identity_cannot_release(self):
        for changed in ({"conclusion": "failure"}, {"head_sha": "b" * 40}, {"head_branch": "feature"},
                        {"event": "pull_request"}):
            with self.subTest(changed=changed):
                self.assertEqual(self.poll([b"{", page(dict(SUCCESS, **changed))])[:3], (1, 2, 20))
        self.assertEqual(self.poll([page(dict(SUCCESS, conclusion="cancelled"), SUCCESS)])[:3], (0, 1, 0))

    def test_access_denied_stops_immediately(self):
        # GitHub sends x-ratelimit-remaining with every response; only zero means the limit.
        for name, denied in (
                ("403 без заголовков", lambda: HTTPError("url", 403, "Forbidden", {}, None)),
                ("403 с обычными заголовками GitHub", lambda: http_error(
                    403, b'{"message": "Resource not accessible by integration"}',
                    x_ratelimit_remaining=4999, x_ratelimit_reset=NOW + 3600))):
            with self.subTest(name):
                code, calls, elapsed, log = self.poll([denied()])
                self.assertEqual((code, calls, elapsed), (1, 1, 0))
                self.assertIn("отказал в чтении CI", log)

    def test_rate_limit_waits_as_github_asks(self):
        # GitHub reports the primary and the secondary rate limit as 403 or 429 with
        # retry-after, x-ratelimit-remaining: 0 or a "rate limit" message, not as access denial.
        for name, limited, wait in (
                ("403, x-ratelimit-remaining: 0", lambda: http_error(
                    403, b'{"message": "API rate limit exceeded for installation ID 1."}',
                    x_ratelimit_remaining=0, x_ratelimit_reset=NOW + 300), 300),
                ("403, secondary rate limit, retry-after", lambda: http_error(
                    403, b'{"message": "You have exceeded a secondary rate limit."}', retry_after=60), 60),
                ("403, только текст", lambda: http_error(
                    403, b'{"message": "You have exceeded a secondary rate limit."}'), 60),
                ("429, retry-after", lambda: http_error(429, retry_after=90), 90),
                ("429, x-ratelimit-remaining: 0", lambda: http_error(
                    429, x_ratelimit_remaining=0, x_ratelimit_reset=NOW + 45), 45)):
            with self.subTest(name):
                code, calls, elapsed, log = self.poll([limited(), page(SUCCESS)], max_pause=wait)
                self.assertEqual((code, calls, elapsed), (0, 2, wait))
                self.assertIn("::warning::", log)
                self.assertNotIn("::error::", log)

    def test_rate_limits_are_not_consecutive_failures(self):
        limited = [http_error(429, retry_after=60) for _ in range(4)]
        self.assertEqual(self.poll([*limited, page(SUCCESS)], max_pause=60)[:3], (0, 5, 240))

    def test_rate_limit_beyond_the_deadline_stops_with_its_reason(self):
        code, calls, elapsed, log = self.poll([http_error(403, x_ratelimit_remaining=0, x_ratelimit_reset=NOW + 4600)])
        self.assertEqual((code, calls, elapsed), (1, 1, 0))
        self.assertIn("ограничил частоту запросов", log)
        self.assertNotIn("отказал в чтении CI", log)

    def test_transient_errors_do_not_extend_the_overall_deadline(self):
        code, calls, elapsed, log = self.poll(itertools.cycle([page(ACTIVE), b"{"]))
        self.assertEqual((code, calls, elapsed), (1, 225, 4500))
        self.assertIn("75 минут", log)


if __name__ == "__main__":
    unittest.main()
