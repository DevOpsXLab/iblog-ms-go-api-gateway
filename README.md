# api-gateway

The public REST edge. It has no database.

```sh
go run ./cmd/gateway   # :8080
```

Every route is listed in one file: [`internal/interfaces/http/router/router.go`](internal/interfaces/http/router/router.go).

| Path | What serves it |
|---|---|
| `/healthz` | liveness |
| `/v1/...` | REST to gRPC, transcoded from the `google.api.http` annotations in each service's proto |
| `/v1/uploads` | media-service upload proxy |
| `/api/...` | the monolith's API for the existing web, admin and mobile clients (`interfaces/http/compat`) |
| `/api/guard/...` | identity's `AccessService` (the monolith's Guard) |

## Middleware

Requests pass through the middleware in this order:

1. recover
2. request id
3. access log
4. CORS
5. per-IP rate limit (stricter on `/auth/`)
6. JWT check against JWKS, plus the Redis revocation check
7. per-user rate limit
8. timeout

Uploads get a longer timeout. Paths ending in `/stream` (server-sent events) have no timeout.

Step 6 also runs the `app.access` gate: Guard's access policies, refreshed from identity every 30 seconds. The gate records the request's `env.*` attributes (`ip`, `time`, `weekday`, `date`, `now`, `method`, `origin`) and forwards them to every service as gRPC metadata `x-access-env`. Clients cannot set this header themselves; the transcoder drops `Grpc-Metadata-X-Access-Env`.

When the JWKS cannot be fetched, the gateway answers 503 (`auth.unavailable`), not 401. An identity outage therefore does not sign everyone out.

## Layout (DDD)

- `cmd/gateway`: main
- `internal/app`: wiring (`app.go`) and `config`
- `internal/application/session`: the session-token and stream-ticket use cases
- `internal/infrastructure`: `jwtx`, `redisstore`, `upstream` (gRPC connections and the media proxy), `topics`
- `internal/interfaces/http`: `router`, `middleware`, `transcoder`, `compat`

Contracts (`proto/` → `gen/`) come from the `contracts` repo via `contracts/scripts/sync-proto.sh`. Do not edit them here.

## Environment

These variables come on top of the upstream addresses (`*_GRPC_ADDR`, `MEDIA_HTTP_URL`), `JWKS_URL` and `REDIS_URL`:

- `INTERNAL_TOKEN`: compat calls internal RPCs (users by id).
- `PUBLIC_URL`: used in RSS, the sitemap and prerendered pages.
- `CAPTCHA_SITE_KEY`
- `CORS_ORIGINS`
- `RATE_LIMIT`
- `AUTH_RATE_LIMIT`
- `TRUST_PROXY`
- `REQUEST_TIMEOUT`
- `UPLOAD_TIMEOUT`
