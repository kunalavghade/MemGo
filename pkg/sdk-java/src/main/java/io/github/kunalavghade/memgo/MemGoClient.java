package io.github.kunalavghade.memgo;

import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.PropertyNamingStrategies;
import com.fasterxml.jackson.databind.SerializationFeature;
import com.fasterxml.jackson.databind.json.JsonMapper;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule;
import java.io.IOException;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpRequest.BodyPublishers;
import java.net.http.HttpResponse;
import java.net.http.HttpResponse.BodyHandlers;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Map;
import java.util.Objects;

public final class MemGoClient {
  private static final Duration DEFAULT_TIMEOUT = Duration.ofSeconds(15);
  private static final ObjectMapper JSON =
      JsonMapper.builder()
          .addModule(new JavaTimeModule())
          .propertyNamingStrategy(PropertyNamingStrategies.SNAKE_CASE)
          .serializationInclusion(JsonInclude.Include.NON_NULL)
          .disable(SerializationFeature.WRITE_DATES_AS_TIMESTAMPS)
          .disable(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES)
          .build();

  private final HttpClient http;
  private final String baseUrl;
  private final String tenantId;
  private final String apiKey;
  private final Duration timeout;

  private MemGoClient(Builder builder) {
    this.baseUrl = builder.baseUrl;
    this.tenantId = Objects.requireNonNull(builder.tenantId, "tenantId");
    this.apiKey = builder.apiKey;
    this.timeout = builder.timeout;
    this.http = builder.http != null ? builder.http : HttpClient.newBuilder().connectTimeout(timeout).build();
  }

  public static Builder builder(String baseUrl) {
    return new Builder(baseUrl);
  }

  public MemoryChange create(NewMemory memory, MemoryScope scope) {
    return send("POST", "/v1/memories", scoped(memory, scope), MemoryChange.class);
  }

  public Memory get(String memoryId) {
    return send("GET", memoryPath(memoryId), null, Memory.class);
  }

  public MemoryChange update(String memoryId, MemoryUpdate update) {
    return send("PATCH", memoryPath(memoryId), update, MemoryChange.class);
  }

  public MemoryChange delete(String memoryId) {
    return send("DELETE", memoryPath(memoryId), null, MemoryChange.class);
  }

  public MemoryHistory history(String memoryId) {
    return send("GET", memoryPath(memoryId) + "/history", null, MemoryHistory.class);
  }

  public void feedback(String memoryId, boolean helpful) {
    send("POST", memoryPath(memoryId) + "/feedback", Map.of("helpful", helpful), Object.class);
  }

  public void link(String memoryId, String relatedMemoryId, String relationType) {
    var body = Map.of("related_memory_id", relatedMemoryId, "relation_type", relationType);
    send("POST", memoryPath(memoryId) + "/links", body, Object.class);
  }

  public SearchResult search(SearchRequest request, MemoryScope scope) {
    return send("POST", "/v1/memories/search", scoped(request, scope), SearchResult.class);
  }

  public ExtractionTask extract(String text, MemoryScope scope) {
    return send("POST", "/v1/memories/extract", scoped(Map.of("text", text), scope), ExtractionTask.class);
  }

  public TenantUsage usage() {
    return send("GET", "/v1/tenants/" + encode(tenantId) + "/usage", null, TenantUsage.class);
  }

  private ObjectNode scoped(Object request, MemoryScope scope) {
    ObjectNode body = JSON.valueToTree(request);
    body.setAll((ObjectNode) JSON.valueToTree(scope));
    return body.put("tenant_id", tenantId);
  }

  private <T> T send(String method, String path, Object body, Class<T> responseType) {
    try {
      HttpResponse<String> response = http.send(request(method, path, body), BodyHandlers.ofString());
      if (response.statusCode() >= 300) {
        String requestId = response.headers().firstValue("X-Request-ID").orElse("");
        throw new MemGoException(response.statusCode(), errorMessage(response.body()), requestId);
      }
      return JSON.readValue(response.body(), responseType);
    } catch (IOException e) {
      throw new MemGoException("calling " + method + " " + path + " failed", e);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      throw new MemGoException("calling " + method + " " + path + " was interrupted", e);
    }
  }

  private HttpRequest request(String method, String path, Object body) throws JsonProcessingException {
    var publisher = body == null ? BodyPublishers.noBody() : BodyPublishers.ofString(JSON.writeValueAsString(body));
    var request =
        HttpRequest.newBuilder(URI.create(baseUrl + path))
            .timeout(timeout)
            .header("X-Tenant-ID", tenantId)
            .header("Content-Type", "application/json")
            .method(method, publisher);
    if (apiKey != null && !apiKey.isBlank()) {
      request.header("Authorization", "Bearer " + apiKey);
    }
    return request.build();
  }

  private static String errorMessage(String body) {
    try {
      return JSON.readTree(body).path("error").asText(body);
    } catch (JsonProcessingException e) {
      return body;
    }
  }

  private static String memoryPath(String memoryId) {
    return "/v1/memories/" + encode(memoryId);
  }

  private static String encode(String segment) {
    return URLEncoder.encode(segment, StandardCharsets.UTF_8).replace("+", "%20");
  }

  public static final class Builder {
    private final String baseUrl;
    private String tenantId;
    private String apiKey;
    private Duration timeout = DEFAULT_TIMEOUT;
    private HttpClient http;

    private Builder(String baseUrl) {
      if (!baseUrl.startsWith("http://") && !baseUrl.startsWith("https://")) {
        throw new IllegalArgumentException("invalid baseUrl: " + baseUrl);
      }
      this.baseUrl = baseUrl.replaceAll("/+$", "");
    }

    public Builder tenantId(String tenantId) {
      this.tenantId = tenantId;
      return this;
    }

    public Builder apiKey(String apiKey) {
      this.apiKey = apiKey;
      return this;
    }

    public Builder timeout(Duration timeout) {
      this.timeout = timeout;
      return this;
    }

    public Builder httpClient(HttpClient http) {
      this.http = http;
      return this;
    }

    public MemGoClient build() {
      return new MemGoClient(this);
    }
  }
}
