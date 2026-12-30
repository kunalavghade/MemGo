# MemGo Java SDK

Needs Java 17. Uses the JDK HTTP client and Jackson.

```java
var client = MemGoClient.builder("http://localhost:8080").tenantId("acme").apiKey(key).build();
client.create(NewMemory.of("prefers aisle seats", "preference"), MemoryScope.TENANT);
var found = client.search(SearchRequest.of("seating", 5), MemoryScope.TENANT);
```

Build and test with `mvn verify`.
