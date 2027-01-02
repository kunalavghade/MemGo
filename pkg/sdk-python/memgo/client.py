import json
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional


class MemGoError(Exception):
    def __init__(self, status_code: int, message: str, request_id: str = "") -> None:
        self.status_code = status_code
        self.message = message
        self.request_id = request_id
        detail = f" (request_id={request_id})" if request_id else ""
        super().__init__(f"memgo api status {status_code}{detail}: {message}")


def _without_empty(**fields: str) -> Dict[str, str]:
    return {name: value for name, value in fields.items() if value}


class MemGoClient:
    def __init__(
        self,
        base_url: str,
        tenant_id: str = "",
        api_key: str = "",
        timeout: float = 15.0,
    ) -> None:
        cleaned = base_url.strip().rstrip("/")
        if not cleaned.startswith(("http://", "https://")):
            raise ValueError(f"invalid base_url: {base_url!r}")
        self.base_url = cleaned
        self.tenant_id = tenant_id.strip()
        self.api_key = api_key.strip()
        self.timeout = timeout

    def create(
        self,
        content: str,
        memory_type: str = "episodic",
        tenant_id: Optional[str] = None,
        importance: float = 0.0,
        confidence: float = 0.0,
        metadata: Optional[Dict[str, Any]] = None,
        session_id: str = "",
        agent_id: str = "",
        namespace: str = "",
        expires_at: str = "",
        occurred_at: str = "",
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        payload: Dict[str, Any] = {
            "tenant_id": tid,
            "memory_type": memory_type,
            "content": content,
            "importance": importance,
            "confidence": confidence,
        }
        if metadata is not None:
            payload["metadata"] = metadata
        payload.update(
            _without_empty(
                session_id=session_id,
                agent_id=agent_id,
                namespace=namespace,
                expires_at=expires_at,
                occurred_at=occurred_at,
            )
        )
        return self._request("POST", "/v1/memories", tid, payload)

    def get(self, memory_id: str, tenant_id: Optional[str] = None) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}"
        return self._request("GET", path, tid)

    def update(
        self,
        memory_id: str,
        expected_version: int,
        content: Optional[str] = None,
        memory_type: Optional[str] = None,
        importance: Optional[float] = None,
        confidence: Optional[float] = None,
        metadata: Optional[Dict[str, Any]] = None,
        tenant_id: Optional[str] = None,
        expires_at: str = "",
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        payload: Dict[str, Any] = {"expected_version": expected_version}
        if content is not None:
            payload["content"] = content
        if memory_type is not None:
            payload["memory_type"] = memory_type
        if importance is not None:
            payload["importance"] = importance
        if confidence is not None:
            payload["confidence"] = confidence
        if metadata is not None:
            payload["metadata"] = metadata
        if expires_at:
            payload["expires_at"] = expires_at
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}"
        return self._request("PATCH", path, tid, payload)

    def delete(self, memory_id: str, tenant_id: Optional[str] = None) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}"
        return self._request("DELETE", path, tid)

    def feedback(
        self, memory_id: str, helpful: bool, tenant_id: Optional[str] = None
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}/feedback"
        return self._request("POST", path, tid, {"helpful": helpful})

    def history(self, memory_id: str, tenant_id: Optional[str] = None) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}/history"
        return self._request("GET", path, tid)

    def link(
        self,
        memory_id: str,
        related_memory_id: str,
        relation_type: str,
        tenant_id: Optional[str] = None,
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/memories/{urllib.parse.quote(memory_id, safe='')}/links"
        payload = {
            "related_memory_id": related_memory_id,
            "relation_type": relation_type,
        }
        return self._request("POST", path, tid, payload)

    def extract_async(
        self,
        text: str,
        tenant_id: Optional[str] = None,
        agent_id: str = "",
        namespace: str = "",
        session_id: str = "",
        occurred_at: str = "",
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        payload: Dict[str, Any] = {"tenant_id": tid, "text": text}
        if occurred_at:
            payload["occurred_at"] = occurred_at
        if session_id:
            payload["session_id"] = session_id
        if agent_id:
            payload["agent_id"] = agent_id
        if namespace:
            payload["namespace"] = namespace
        return self._request("POST", "/v1/memories/extract", tid, payload)

    def search(
        self,
        query: str = "",
        embedding: Optional[List[float]] = None,
        limit: int = 10,
        consistency: str = "eventual",
        min_event_id: int = 0,
        memory_type: str = "",
        filter_by: Optional[Dict[str, Any]] = None,
        tenant_id: Optional[str] = None,
        session_id: str = "",
        agent_id: str = "",
        namespace: str = "",
    ) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        payload: Dict[str, Any] = {
            "tenant_id": tid,
            "limit": limit,
            "consistency": consistency,
        }
        if query:
            payload["query"] = query
        if embedding is not None:
            payload["embedding"] = embedding
        if min_event_id > 0:
            payload["min_event_id"] = min_event_id
        if memory_type:
            payload["memory_type"] = memory_type
        if filter_by is not None:
            payload["filter"] = filter_by
        payload.update(
            _without_empty(
                session_id=session_id, agent_id=agent_id, namespace=namespace
            )
        )
        return self._request("POST", "/v1/memories/search", tid, payload)

    def usage(self, tenant_id: Optional[str] = None) -> Dict[str, Any]:
        tid = tenant_id or self.tenant_id
        path = f"/v1/tenants/{urllib.parse.quote(tid, safe='')}/usage"
        return self._request("GET", path, tid)

    def _request(
        self,
        method: str,
        path: str,
        tenant_id: str,
        body: Optional[Dict[str, Any]] = None,
    ) -> Dict[str, Any]:
        headers: Dict[str, str] = {}
        if tenant_id:
            headers["X-Tenant-ID"] = tenant_id
        if self.api_key:
            headers["Authorization"] = f"Bearer {self.api_key}"
        data = None
        if body is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(body).encode("utf-8")

        req = urllib.request.Request(
            self.base_url + path,
            data=data,
            headers=headers,
            method=method,
        )
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read()
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as err:
            raw = err.read().decode("utf-8", errors="replace").strip()
            message = raw
            try:
                parsed = json.loads(raw)
                if isinstance(parsed, dict) and parsed.get("error"):
                    message = str(parsed["error"])
            except json.JSONDecodeError:
                pass
            request_id = err.headers.get("X-Request-ID", "") if err.headers else ""
            raise MemGoError(err.code, message, request_id) from err
