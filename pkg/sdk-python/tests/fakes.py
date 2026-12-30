from memgo import MemGoClient


class FakeClient(MemGoClient):
    def __init__(self):
        super().__init__("http://memgo.test", tenant_id="t-1")
        self.calls = []

    def _request(self, method, path, tenant_id, body=None):
        self.calls.append((path, body))
        memory = {"id": "m-1", "content": "likes tea", "memory_type": "semantic", "metadata": {"topic": "drinks"}}
        if path.endswith("/search"):
            return {"items": [{"memory": memory, "score": 0.9, "source": "fused"}]}
        return {"memory": memory, "event_id": 1}
