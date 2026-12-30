package io.github.kunalavghade.memgo;

import java.time.Instant;
import java.util.Map;

public record MemoryUpdate(
    long expectedVersion,
    String content,
    String memoryType,
    Double importance,
    Double confidence,
    Map<String, Object> metadata,
    Instant expiresAt) {
  public static MemoryUpdate content(long expectedVersion, String content) {
    return new MemoryUpdate(expectedVersion, content, null, null, null, null, null);
  }
}
