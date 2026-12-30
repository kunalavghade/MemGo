package io.github.kunalavghade.memgo;

import java.util.List;

public record SearchResult(List<Item> items, List<String> degradedStores, long latencyMs) {
  public record Item(Memory memory, double score, String source) {}
}
