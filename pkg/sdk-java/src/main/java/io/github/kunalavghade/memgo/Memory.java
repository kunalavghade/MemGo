package io.github.kunalavghade.memgo;

import java.time.Instant;
import java.util.Map;

public record Memory(
    String id,
    String tenantId,
    String agentId,
    String namespace,
    String sessionId,
    String memoryType,
    String content,
    double importance,
    double confidence,
    long accessCount,
    double feedbackScore,
    Map<String, Object> metadata,
    long version,
    long lastEventId,
    Instant createdAt,
    Instant updatedAt,
    Instant expiresAt) {}
