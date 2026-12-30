package io.github.kunalavghade.memgo;

import java.util.Map;

public record SearchRequest(
    String query, Integer limit, String memoryType, Map<String, Object> filter, String consistency, Long minEventId) {
  public static SearchRequest of(String query, int limit) {
    return new SearchRequest(query, limit, null, null, null, null);
  }
}
