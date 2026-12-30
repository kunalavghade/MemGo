package io.github.kunalavghade.memgo;

public class MemGoException extends RuntimeException {
  private final int statusCode;
  private final String requestId;

  MemGoException(int statusCode, String message, String requestId) {
    super("memgo api status " + statusCode + (requestId.isEmpty() ? "" : " (request_id=" + requestId + ")") + ": " + message);
    this.statusCode = statusCode;
    this.requestId = requestId;
  }

  MemGoException(String message, Throwable cause) {
    super(message, cause);
    this.statusCode = 0;
    this.requestId = "";
  }

  public int statusCode() {
    return statusCode;
  }

  public String requestId() {
    return requestId;
  }
}
