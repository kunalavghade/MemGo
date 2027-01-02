import os
import unittest

from stack import TenantCase, call

TENANT = os.environ["LOCAL_TENANT"]
TENANT_KEY = os.environ["LOCAL_TENANT_KEY"]
READER_KEY = os.environ["LOCAL_READER_KEY"]
QUOTA_TENANT = os.environ["LOCAL_QUOTA_TENANT"]


class Access(TenantCase):
    def test_health_checks_and_dashboard_are_open(self):
        for path in ("/healthz", "/readyz", "/metrics", "/"):
            self.assertEqual(call("GET", path, key="").status, 200, path)

    def test_missing_and_wrong_keys_are_refused(self):
        for key in ("", "wrong"):
            self.assertEqual(call("POST", "/v1/memories/search", {"query": "x"}, tenant=TENANT, key=key).status, 401)

    def test_tenant_key_cannot_reach_another_tenant(self):
        secret = self.remember("The vault code is on the blue card")
        memory_id = secret["memory"]["id"]
        attempts = [
            call("GET", f"/v1/memories/{memory_id}", tenant=self.tenant, key=TENANT_KEY),
            call("POST", "/v1/memories/search", {"tenant_id": self.tenant, "query": "vault"}, key=TENANT_KEY),
            call("DELETE", f"/v1/tenants/{self.tenant}", key=TENANT_KEY),
        ]
        self.assertEqual([reply.status for reply in attempts], [403, 403, 403])
        self.assertEqual(self.request("GET", f"/v1/memories/{memory_id}").status, 200)

    def test_reader_key_cannot_write(self):
        body = {"memory_type": "semantic", "content": "x"}
        self.assertEqual(call("POST", "/v1/memories", body, tenant=TENANT, key=READER_KEY).status, 403)
        self.assertEqual(call("POST", "/v1/memories/search", {"query": "x"}, tenant=TENANT, key=READER_KEY).status, 200)

    def test_quota_stops_new_memories(self):
        self.addCleanup(lambda: call("DELETE", f"/v1/tenants/{QUOTA_TENANT}", tenant=QUOTA_TENANT))
        body = {"memory_type": "semantic", "content": "counted"}
        statuses = [call("POST", "/v1/memories", body, tenant=QUOTA_TENANT).status for _ in range(4)]
        self.assertEqual(statuses, [201, 201, 201, 507])


if __name__ == "__main__":
    unittest.main()
