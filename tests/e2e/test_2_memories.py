import os
import unittest
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone

from memgo import MemGoClient
from stack import ADMIN_KEY, BASE_URL, TenantCase, call, eventually


class Memories(TenantCase):
    def test_create_read_update_history_delete(self):
        created = self.remember("Prefers Go", metadata={"source": "chat"})
        path = f"/v1/memories/{created['memory']['id']}"
        self.assertEqual(self.request("GET", path)["metadata"], {"source": "chat"})

        updated = self.request("PATCH", path, {"expected_version": 1, "content": "Prefers Rust"})
        self.assertEqual((updated.status, updated["memory"]["version"]), (200, 2))
        self.assertEqual(self.request("PATCH", path, {"expected_version": 1, "content": "late"}).status, 409)

        events = [event["event_type"] for event in self.request("GET", path + "/history")["events"]]
        self.assertEqual(events, ["MemoryCreated", "MemoryUpdated"])

        self.assertEqual(self.request("DELETE", path).status, 200)
        self.assertEqual(self.request("GET", path).status, 404)

    def test_only_one_of_many_simultaneous_updates_wins(self):
        path = f"/v1/memories/{self.remember('Counter at zero')['memory']['id']}"

        def update(number):
            return self.request("PATCH", path, {"expected_version": 1, "content": f"Counter at {number}"}).status

        with ThreadPoolExecutor(8) as pool:
            statuses = sorted(pool.map(update, range(8)))
        self.assertEqual(statuses, [200] + [409] * 7)

    def test_bad_input_is_refused(self):
        for body in ({"memory_type": "semantic"}, {"content": "x", "surprise": True}, ["not an object"]):
            self.assertEqual(self.request("POST", "/v1/memories", body).status, 400, body)

    def test_malformed_tenant_id_is_refused(self):
        body = {"memory_type": "semantic", "content": "x"}
        self.assertEqual(self.request("POST", "/v1/memories", body, tenant="acme").status, 400)

    def test_relative_dates_are_saved_as_real_dates(self):
        last = self.remember("Tomas moved house yesterday", occurred_at="2023-05-08T09:00:00+05:30")
        self.assertEqual(last["memory"]["content"], "Tomas moved house yesterday (7 May 2023)")
        self.assertEqual(self.found("7 May 2023", last), ["Tomas moved house yesterday (7 May 2023)"])

    def test_expired_memories_are_not_found(self):
        soon = datetime.now(timezone.utc) + timedelta(seconds=4)
        last = self.remember("The door code today is 4417", expires_at=soon.isoformat())
        self.assertTrue(self.found("door code", last))
        eventually(lambda: not self.found("door code"), "expiry", timeout=20)

    def test_wiping_a_tenant_leaves_nothing(self):
        last = self.remember("Forget me completely")
        self.wait_until_indexed(last)
        self.assertEqual(self.request("DELETE", f"/v1/tenants/{self.tenant}").status, 200)
        self.assertEqual(self.found("forget me"), [])
        self.assertEqual(self.request("GET", f"/v1/memories/{last['memory']['id']}").status, 404)

    def test_python_sdk(self):
        client = MemGoClient(base_url=BASE_URL, tenant_id=self.tenant, api_key=ADMIN_KEY)
        created = client.create(content="Plays the cello", memory_type="profile")
        self.assertEqual(client.get(created["memory"]["id"])["content"], "Plays the cello")

    def test_metrics_count_requests(self):
        self.remember("Counted")
        self.assertIn("memgo_http_requests_total", call("GET", "/metrics", key="").body)


if __name__ == "__main__":
    unittest.main()
