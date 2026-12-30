import io
import json
import unittest
import urllib.error
from unittest.mock import patch

from memgo import MemGoClient, MemGoError


class FakeResponse:
    def __init__(self, payload):
        self._raw = json.dumps(payload).encode("utf-8")

    def read(self):
        return self._raw

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False


class TestMemGoClient(unittest.TestCase):
    def test_rejects_invalid_base_url(self):
        with self.assertRaises(ValueError):
            MemGoClient("localhost:8080")

    def test_crud_and_headers(self):
        captured = []

        def fake_urlopen(req, timeout=0):
            captured.append((req.get_method(), req.full_url, dict(req.header_items()), req.data, timeout))
            if req.full_url.endswith("/v1/memories"):
                return FakeResponse({"memory": {"id": "m-1"}, "event_id": 1})
            if req.full_url.endswith("/history"):
                return FakeResponse({"memory_id": "m-1", "events": []})
            return FakeResponse({"items": []})

        client = MemGoClient("http://memgo.local:8080/", tenant_id="t-1", api_key="secret", timeout=5.0)
        with patch("urllib.request.urlopen", side_effect=fake_urlopen):
            created = client.create("prefers go", memory_type="preference", importance=0.9)
            self.assertEqual(created["memory"]["id"], "m-1")
            client.history("m-1")
            client.search(query="go", limit=5, consistency="session", min_event_id=1)

        method, url, headers, _data, timeout = captured[0]
        self.assertEqual(method, "POST")
        self.assertEqual(url, "http://memgo.local:8080/v1/memories")
        self.assertEqual(headers.get("Authorization"), "Bearer secret")
        self.assertEqual(headers.get("X-tenant-id"), "t-1")
        self.assertEqual(timeout, 5.0)

    def test_session_scope_expiry_and_feedback(self):
        bodies = []

        def fake_urlopen(req, timeout=0):
            bodies.append((req.full_url, json.loads(req.data)))
            return FakeResponse({})

        client = MemGoClient("http://memgo.local:8080", tenant_id="t-1")
        with patch("urllib.request.urlopen", side_effect=fake_urlopen):
            client.create("likes tea", session_id="s-1", expires_at="2030-01-01T00:00:00Z")
            client.search(query="tea", session_id="s-1", agent_id="a-1")
            client.feedback("m-1", helpful=False)

        self.assertEqual(bodies[0][1]["session_id"], "s-1")
        self.assertEqual(bodies[0][1]["expires_at"], "2030-01-01T00:00:00Z")
        self.assertNotIn("namespace", bodies[0][1])
        self.assertEqual((bodies[1][1]["session_id"], bodies[1][1]["agent_id"]), ("s-1", "a-1"))
        self.assertEqual(bodies[2], ("http://memgo.local:8080/v1/memories/m-1/feedback", {"helpful": False}))

    def test_http_error_raises_memgo_error(self):
        err = urllib.error.HTTPError(
            url="http://memgo.local:8080/v1/memories/missing",
            code=404,
            msg="Not Found",
            hdrs={"X-Request-ID": "req-1"},
            fp=io.BytesIO(b'{"error":"resource not found"}'),
        )
        client = MemGoClient("http://memgo.local:8080", tenant_id="t-1")
        with patch("urllib.request.urlopen", side_effect=err):
            with self.assertRaises(MemGoError) as ctx:
                client.get("missing")
        self.assertEqual(ctx.exception.status_code, 404)
        self.assertEqual(ctx.exception.request_id, "req-1")
        self.assertEqual(ctx.exception.message, "resource not found")


if __name__ == "__main__":
    unittest.main()
