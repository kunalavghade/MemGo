import unittest
from concurrent.futures import ThreadPoolExecutor

from stack import TenantCase, call, compose, eventually, is_ready

WRITES = 60


class Recovery(TenantCase):
    note = "kills the workers and Postgres on purpose, so brief connection errors in the Docker logs are expected"

    def tearDown(self):
        compose("up", "-d", "--no-build")
        eventually(is_ready, "restart")

    def store_all(self):
        with ThreadPoolExecutor(8) as pool:
            return list(pool.map(lambda number: self.remember(f"Parcel {number} is on shelf {number}"), range(WRITES)))

    def test_work_survives_killed_workers(self):
        compose("kill", "-s", "KILL", "worker")
        stored = self.store_all()
        compose("start", "worker")
        last = max(stored, key=lambda reply: reply["event_id"])
        self.wait_until_indexed(last)
        for number in (0, WRITES // 2, WRITES - 1):
            self.assertIn(f"Parcel {number} is on shelf {number}", self.found(f"parcel {number}"))

    def test_saved_memories_survive_a_killed_database(self):
        stored = self.store_all()
        compose("kill", "-s", "KILL", "postgres")
        eventually(lambda: call("GET", "/readyz").status == 503, "the readiness check noticing", timeout=20)
        compose("start", "postgres")
        eventually(is_ready, "reconnecting")
        usage = self.request("GET", f"/v1/tenants/{self.tenant}/usage")
        self.assertEqual(usage["memories"], WRITES)
        self.wait_until_indexed(max(stored, key=lambda reply: reply["event_id"]))


if __name__ == "__main__":
    unittest.main()
