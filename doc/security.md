# Security

MemGo accepts every request until you configure an API key or an OIDC issuer. Configure one before exposing it.

## Who is calling

| Method | Setting | Access |
|---|---|---|
| Global key | `MEMGO_API_KEY` | Every tenant, `admin` |
| Tenant key | `MEMGO_TENANT_API_KEYS=acme:key1,globex:key2:reader` | One tenant. The role is optional and defaults to `admin` |
| JWT | `MEMGO_OIDC_ISSUER` and `MEMGO_OIDC_AUDIENCE` | From the token's claims |

Send the key or token as `Authorization: Bearer <value>` or `X-API-Key`. gRPC callers send the same values as metadata. A malformed tenant key stops the server from starting.

Tokens can come from any OIDC provider with discovery, such as Keycloak, Auth0 or Okta. MemGo verifies tokens; it does not run a login page. Claim names are configurable:

| Claim | Setting | If missing |
|---|---|---|
| `tenant_id` | `MEMGO_OIDC_TENANT_CLAIM` | Token is rejected |
| `role` | `MEMGO_OIDC_ROLE_CLAIM` | `reader` |
| `agent_id` | `MEMGO_OIDC_AGENT_CLAIM` | Every agent in the tenant |
| `namespace` | `MEMGO_OIDC_NAMESPACE_CLAIM` | Every namespace in the tenant |

## What they may do

| Role | Allowed |
|---|---|
| `reader` | Get, search, history, usage |
| `writer` | Everything a reader can, plus create, update, delete, link, feedback, extract |
| `admin` | Everything a writer can, plus `DELETE /v1/tenants/{id}` |

A caller tied to an agent or namespace sees `404` for memories outside it and cannot wipe the tenant.

## TLS and client certificates

Set `MEMGO_TLS_CERT_FILE` and `MEMGO_TLS_KEY_FILE` to serve HTTPS and gRPC over TLS. A renewed certificate file is picked up without a restart.

Add `MEMGO_TLS_CLIENT_CA_FILE` to require a client certificate from that authority on every `/v1` and gRPC call. Health checks, `/metrics` and the dashboard page stay reachable without one. API keys and tokens still apply on top.

MemGo's own processes talk to each other only through Postgres. Protect that link with `sslmode=verify-full`, plus `sslcert` and `sslkey` for client certificates, in `DATABASE_URL`.

## Quotas

`MEMGO_MEMORY_QUOTA` caps stored memories per tenant and `MEMGO_TENANT_MEMORY_QUOTAS=acme:50000,free:1000` overrides it. `0` means no limit. A write over the limit gets `507`. The limit holds under parallel writes.

## Personal data

`MEMGO_MASK_PII=true` replaces emails, phone numbers, card numbers, US social security numbers and common API keys in memory text, extraction text and search queries before they are stored, queued or sent to a model.

It uses patterns, so it does not find names or addresses, and it does not touch `metadata` or memories stored earlier.

`DELETE /v1/tenants/{id}` removes a tenant's memories, history and tasks from Postgres.
