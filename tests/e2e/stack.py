import json
import os
import subprocess
import time
import unittest
import urllib.error
import urllib.request
import uuid

COMPOSE_FILE = os.environ["MEMGO_COMPOSE_FILE"]
ENV_FILE = os.environ["MEMGO_ENV_FILE"]
BASE_URL = f"http://localhost:{os.environ['LOCAL_PORT']}"
GRPC_ADDR = f"localhost:{os.environ['LOCAL_GRPC_PORT']}"
ADMIN_KEY = os.environ["LOCAL_API_KEY"]
REQUEST_TIMEOUT_SECONDS = 30
BACKGROUND_TIMEOUT_SECONDS = 90


class Reply:
    def __init__(self, status, body):
        self.status = status
        self.body = body

    def __getitem__(self, key):
        return self.body[key]


def call(method, path, body=None, tenant="", key=ADMIN_KEY):
    headers = {"Content-Type": "application/json"}
    if tenant:
        headers["X-Tenant-ID"] = tenant
    if key:
        headers["Authorization"] = f"Bearer {key}"
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(BASE_URL + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(request, timeout=REQUEST_TIMEOUT_SECONDS) as response:
            return Reply(response.status, decode(response.read()))
    except urllib.error.HTTPError as error:
        return Reply(error.code, decode(error.read()))


def decode(raw):
    try:
        return json.loads(raw)
    except ValueError:
        return raw.decode(errors="replace")


def compose(*args, stdin=None):
    command = ["docker", "compose", "--env-file", ENV_FILE, "-f", COMPOSE_FILE, *args]
    result = subprocess.run(command, input=stdin, capture_output=True, text=True, timeout=120)
    if result.returncode != 0:
        raise AssertionError(f"docker compose {' '.join(args)} failed: {result.stderr[-800:]}")
    return result.stdout


def eventually(check, what, timeout=BACKGROUND_TIMEOUT_SECONDS):
    deadline = time.monotonic() + timeout
    while True:
        found = check()
        if found:
            return found
        if time.monotonic() > deadline:
            raise AssertionError(f"{what} did not happen within {timeout} seconds")
        time.sleep(0.5)


def is_ready():
    try:
        return call("GET", "/readyz").status == 200
    except OSError:
        return False


class TenantCase(unittest.TestCase):
    def setUp(self):
        self.tenant = str(uuid.uuid4())
        self.addCleanup(lambda: call("DELETE", f"/v1/tenants/{self.tenant}", tenant=self.tenant))

    def request(self, method, path, body=None, **options):
        return call(method, path, body, tenant=options.pop("tenant", self.tenant), **options)

    def remember(self, content, **fields):
        reply = self.request("POST", "/v1/memories", {"memory_type": "semantic", "content": content, **fields})
        self.assertEqual(reply.status, 201, reply.body)
        return reply

    def search(self, query, after=None, **fields):
        body = {"query": query, "limit": 5, **fields}
        if after is not None:
            body.update(consistency="session", min_event_id=after["event_id"])
        reply = self.request("POST", "/v1/memories/search", body)
        self.assertEqual(reply.status, 200, reply.body)
        return reply

    def found(self, query, after=None, **fields):
        return [item["memory"]["content"] for item in self.search(query, after, **fields)["items"]]

    def wait_until_indexed(self, last):
        def indexed():
            return not self.search("ready?", last).body.get("degraded_stores")
        eventually(indexed, "indexing")
