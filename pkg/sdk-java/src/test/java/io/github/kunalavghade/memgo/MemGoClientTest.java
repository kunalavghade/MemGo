package io.github.kunalavghade.memgo;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

class MemGoClientTest {
  private record Call(String method, String path, String authorization, String tenant, String body) {}

  private final List<Call> calls = new ArrayList<>();
  private HttpServer server;
  private MemGoClient client;
  private int status = 200;
  private String reply = "{}";

  @BeforeEach
  void start() throws IOException {
    server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
    server.createContext("/", exchange -> {
      var headers = exchange.getRequestHeaders();
      var body = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
      calls.add(new Call(exchange.getRequestMethod(), exchange.getRequestURI().getRawPath(),
          headers.getFirst("Authorization"), headers.getFirst("X-Tenant-ID"), body));
      byte[] payload = reply.getBytes(StandardCharsets.UTF_8);
      exchange.getResponseHeaders().add("X-Request-ID", "req-1");
      exchange.sendResponseHeaders(status, payload.length);
      exchange.getResponseBody().write(payload);
      exchange.close();
    });
    server.start();
    var address = "http://localhost:" + server.getAddress().getPort() + "/";
    client = MemGoClient.builder(address).tenantId("t-1").apiKey("secret").build();
  }

  @AfterEach
  void stop() {
    server.stop(0);
  }

  @Test
  void createSendsScopeAndCredentials() {
    reply = "{\"memory\":{\"id\":\"m-1\",\"created_at\":\"2030-01-01T00:00:00Z\",\"new_field\":1},\"event_id\":7}";
    var created = client.create(NewMemory.of("likes tea", "preference"), new MemoryScope("a-1", null, "s-1"));

    assertEquals("m-1", created.memory().id());
    assertEquals(7, created.eventId());
    var call = calls.get(0);
    assertEquals("Bearer secret", call.authorization());
    assertEquals("t-1", call.tenant());
    assertTrue(call.body().contains("\"tenant_id\":\"t-1\"") && call.body().contains("\"session_id\":\"s-1\""));
    assertFalse(call.body().contains("namespace"));
  }

  @Test
  void searchReadsRankedItems() {
    reply = "{\"items\":[{\"memory\":{\"id\":\"m-1\",\"content\":\"likes tea\"},\"score\":0.9,\"source\":\"fused\"}],\"latency_ms\":4}";
    var result = client.search(SearchRequest.of("drink", 3), MemoryScope.TENANT);
    assertEquals("likes tea", result.items().get(0).memory().content());
    assertTrue(calls.get(0).body().contains("\"limit\":3"));
  }

  @Test
  void memoryIdsAreEscapedInPaths() {
    client.update("a/b c", MemoryUpdate.content(2, "x"));
    assertEquals("PATCH", calls.get(0).method());
    assertEquals("/v1/memories/a%2Fb%20c", calls.get(0).path());
  }

  @Test
  void historyListsEvents() {
    reply = "{\"memory_id\":\"m-1\",\"events\":[{\"event_id\":3,\"event_type\":\"MemoryCreated\",\"version\":1}]}";
    var history = client.history("m-1");
    assertEquals("MemoryCreated", history.events().get(0).eventType());
    assertEquals("/v1/memories/m-1/history", calls.get(0).path());
  }

  @Test
  void apiErrorsKeepStatusAndRequestId() {
    status = 404;
    reply = "{\"error\":\"resource not found\"}";
    var error = assertThrows(MemGoException.class, () -> client.get("missing"));
    assertEquals(404, error.statusCode());
    assertEquals("req-1", error.requestId());
    assertTrue(error.getMessage().endsWith("resource not found"));
  }
}
