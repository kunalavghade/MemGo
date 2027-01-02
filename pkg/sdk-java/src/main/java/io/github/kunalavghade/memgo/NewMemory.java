package io.github.kunalavghade.memgo;

import java.time.Instant;
import java.time.OffsetDateTime;
import java.util.Map;

public record NewMemory(
    String content,
    String memoryType,
    Double importance,
    Double confidence,
    Map<String, Object> metadata,
    Instant expiresAt,
    OffsetDateTime occurredAt) {
  public NewMemory(
      String content,
      String memoryType,
      Double importance,
      Double confidence,
      Map<String, Object> metadata,
      Instant expiresAt) {
    this(content, memoryType, importance, confidence, metadata, expiresAt, null);
  }

  public static NewMemory of(String content, String memoryType) {
    return new NewMemory(content, memoryType, null, null, null, null, null);
  }

  public NewMemory saidAt(OffsetDateTime time) {
    return new NewMemory(content, memoryType, importance, confidence, metadata, expiresAt, time);
  }
}
