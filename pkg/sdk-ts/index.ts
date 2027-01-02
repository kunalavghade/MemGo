export type MemoryType =
  | "profile"
  | "preference"
  | "skill"
  | "semantic"
  | "episodic";

export type ConsistencyMode = "eventual" | "session" | "strong";

export interface MemGoOptions {
  baseUrl: string;
  tenantId?: string;
  apiKey?: string;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
}

export interface Memory {
  id: string;
  tenant_id: string;
  agent_id?: string;
  namespace?: string;
  session_id?: string;
  memory_type: MemoryType;
  content: string;
  importance: number;
  confidence: number;
  access_count?: number;
  last_accessed_at?: string;
  feedback_score?: number;
  metadata?: Record<string, unknown>;
  version: number;
  last_event_id: number;
  created_at: string;
  updated_at: string;
  expires_at?: string;
}

export interface CreateRequest {
  tenant_id?: string;
  agent_id?: string;
  namespace?: string;
  session_id?: string;
  memory_type?: MemoryType;
  content: string;
  importance?: number;
  confidence?: number;
  metadata?: Record<string, unknown>;
  expires_at?: string;
  occurred_at?: string;
}

export interface CreateResponse {
  memory: Memory;
  event_id: number;
  task_id: string;
  sync_matched: boolean;
}

export interface UpdateRequest {
  expected_version: number;
  memory_type?: MemoryType;
  content?: string;
  importance?: number;
  confidence?: number;
  metadata?: Record<string, unknown>;
  expires_at?: string;
}

export interface DeleteResponse {
  memory_id: string;
  event_id: number;
  task_id: string;
  sync_matched: boolean;
}

export interface FeedbackResponse {
  memory_id: string;
  feedback_score: number;
}

export interface SearchRequest {
  tenant_id?: string;
  agent_id?: string;
  namespace?: string;
  session_id?: string;
  memory_type?: MemoryType;
  query?: string;
  embedding?: number[];
  filter?: Record<string, unknown>;
  limit?: number;
  consistency?: ConsistencyMode;
  min_event_id?: number;
}

export interface RankedMemory {
  memory: Memory;
  score: number;
  source: string;
}

export interface SearchResult {
  items: RankedMemory[];
  degraded_stores?: string[];
  latency_ms: number;
}

export interface HistoryEvent {
  event_id: number;
  memory_id: string;
  tenant_id: string;
  event_type: string;
  version: number;
  payload: Record<string, unknown>;
  created_at: string;
}

export interface HistoryResponse {
  memory_id: string;
  events: HistoryEvent[];
}

export interface Edge {
  memory_id: string;
  related_memory_id: string;
  relation_type: string;
}

export interface ExtractRequest {
  tenant_id?: string;
  agent_id?: string;
  namespace?: string;
  occurred_at?: string;
  session_id?: string;
  text: string;
}

export interface ExtractResponse {
  task_id: string;
  queue_name: string;
  sync_matched: boolean;
}

export interface TenantUsage {
  tenant_id: string;
  memories: number;
  memory_limit?: number;
}

export class MemGoError extends Error {
  readonly statusCode: number;
  readonly requestId: string;

  constructor(statusCode: number, message: string, requestId = "") {
    const detail = requestId ? ` (request_id=${requestId})` : "";
    super(`memgo api status ${statusCode}${detail}: ${message}`);
    this.name = "MemGoError";
    this.statusCode = statusCode;
    this.requestId = requestId;
  }
}

export class MemGoClient {
  private readonly baseUrl: string;
  private readonly tenantId: string;
  private readonly apiKey: string;
  private readonly timeoutMs: number;
  private readonly fetchImpl: typeof fetch;

  constructor(opts: MemGoOptions) {
    const cleaned = opts.baseUrl.trim().replace(/\/+$/, "");
    if (!cleaned.startsWith("http://") && !cleaned.startsWith("https://")) {
      throw new Error(`invalid baseUrl: ${opts.baseUrl}`);
    }
    this.baseUrl = cleaned;
    this.tenantId = (opts.tenantId ?? "").trim();
    this.apiKey = (opts.apiKey ?? "").trim();
    this.timeoutMs = opts.timeoutMs ?? 15000;
    this.fetchImpl = opts.fetchImpl ?? fetch;
  }

  create(req: CreateRequest): Promise<CreateResponse> {
    const tenantId = req.tenant_id ?? this.tenantId;
    return this.request("POST", "/v1/memories", tenantId, {
      ...req,
      tenant_id: tenantId,
    });
  }

  get(memoryId: string, tenantId = this.tenantId): Promise<Memory> {
    return this.request(
      "GET",
      `/v1/memories/${encodeURIComponent(memoryId)}`,
      tenantId,
    );
  }

  update(
    memoryId: string,
    req: UpdateRequest,
    tenantId = this.tenantId,
  ): Promise<CreateResponse> {
    return this.request(
      "PATCH",
      `/v1/memories/${encodeURIComponent(memoryId)}`,
      tenantId,
      req,
    );
  }

  delete(memoryId: string, tenantId = this.tenantId): Promise<DeleteResponse> {
    return this.request(
      "DELETE",
      `/v1/memories/${encodeURIComponent(memoryId)}`,
      tenantId,
    );
  }

  feedback(
    memoryId: string,
    helpful: boolean,
    tenantId = this.tenantId,
  ): Promise<FeedbackResponse> {
    return this.request(
      "POST",
      `/v1/memories/${encodeURIComponent(memoryId)}/feedback`,
      tenantId,
      { helpful },
    );
  }

  history(
    memoryId: string,
    tenantId = this.tenantId,
  ): Promise<HistoryResponse> {
    return this.request(
      "GET",
      `/v1/memories/${encodeURIComponent(memoryId)}/history`,
      tenantId,
    );
  }

  link(
    memoryId: string,
    relatedMemoryId: string,
    relationType: string,
    tenantId = this.tenantId,
  ): Promise<Edge> {
    return this.request(
      "POST",
      `/v1/memories/${encodeURIComponent(memoryId)}/links`,
      tenantId,
      {
        related_memory_id: relatedMemoryId,
        relation_type: relationType,
      },
    );
  }

  extractAsync(req: ExtractRequest): Promise<ExtractResponse> {
    const tenantId = req.tenant_id ?? this.tenantId;
    return this.request("POST", "/v1/memories/extract", tenantId, {
      ...req,
      tenant_id: tenantId,
    });
  }

  search(req: SearchRequest): Promise<SearchResult> {
    const tenantId = req.tenant_id ?? this.tenantId;
    return this.request("POST", "/v1/memories/search", tenantId, {
      ...req,
      tenant_id: tenantId,
    });
  }

  usage(tenantId = this.tenantId): Promise<TenantUsage> {
    return this.request(
      "GET",
      `/v1/tenants/${encodeURIComponent(tenantId)}/usage`,
      tenantId,
    );
  }

  private async request<T>(
    method: string,
    path: string,
    tenantId: string,
    body?: unknown,
  ): Promise<T> {
    const headers: Record<string, string> = {};
    if (tenantId) headers["X-Tenant-ID"] = tenantId;
    if (this.apiKey) headers["Authorization"] = `Bearer ${this.apiKey}`;
    if (body !== undefined) headers["Content-Type"] = "application/json";

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.timeoutMs);
    try {
      const res = await this.fetchImpl(this.baseUrl + path, {
        method,
        headers,
        body: body !== undefined ? JSON.stringify(body) : undefined,
        signal: controller.signal,
      });
      const text = await res.text();
      if (!res.ok) {
        let message = text.trim();
        try {
          const parsed = JSON.parse(text) as { error?: string };
          if (parsed?.error) message = parsed.error;
        } catch {
          message = text.trim();
        }
        throw new MemGoError(
          res.status,
          message,
          res.headers.get("X-Request-ID") ?? "",
        );
      }
      return (text ? JSON.parse(text) : {}) as T;
    } finally {
      clearTimeout(timer);
    }
  }
}
