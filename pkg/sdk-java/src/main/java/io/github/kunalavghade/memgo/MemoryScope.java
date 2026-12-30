package io.github.kunalavghade.memgo;

public record MemoryScope(String agentId, String namespace, String sessionId) {
  public static final MemoryScope TENANT = new MemoryScope(null, null, null);
}
