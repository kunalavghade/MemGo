package io.github.kunalavghade.memgo;

import java.time.Instant;
import java.util.List;
import java.util.Map;

public record MemoryHistory(String memoryId, List<Event> events) {
  public record Event(long eventId, String eventType, long version, Map<String, Object> payload, Instant createdAt) {}
}
