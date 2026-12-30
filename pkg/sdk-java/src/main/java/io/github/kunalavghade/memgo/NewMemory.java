package io.github.kunalavghade.memgo;

import java.time.Instant;
import java.util.Map;

public record NewMemory(
    String content,
    String memoryType,
    Double importance,
    Double confidence,
    Map<String, Object> metadata,
    Instant expiresAt) {
  public static NewMemory of(String content, String memoryType) {
    return new NewMemory(content, memoryType, null, null, null, null);
  }
}
