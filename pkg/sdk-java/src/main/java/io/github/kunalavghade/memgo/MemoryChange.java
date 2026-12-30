package io.github.kunalavghade.memgo;

public record MemoryChange(Memory memory, String memoryId, long eventId, String taskId, boolean syncMatched) {}
