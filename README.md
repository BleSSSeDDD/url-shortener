# URL Shortener

Go URL shortener with a [web form](http://localhost) and a JSON API. PostgreSQL stores links and visits. Redis caches redirects.

```sh
cp .env.example .env
docker compose up --wait
curl -H 'Content-Type: application/json' -d '{"url":"https://example.com","custom_code":"demo","ttl_seconds":86400}' http://localhost/api/v1/shorten
```

[Open the link](http://localhost/r/demo) · [Visit stats](http://localhost/stats/demo) · [Stats JSON](http://localhost/api/v1/stats/demo) · [Health](http://localhost/health)

Omit `custom_code` and `ttl_seconds` to reuse the permanent code for a URL. Custom codes stay reserved after expiry (`409` on conflict).

Visits are recorded asynchronously. To route them through local Kafka, run `KAFKA_BROKER=kafka:9092 docker compose --profile kafka up -d`.

### Local build and tests

The default stack pulls a prebuilt server. For k6, set `RATE_LIMIT_PER_MINUTE=0` in `.env` before startup (default 60 creations per IP).

```sh
docker compose -f docker-compose.yml -f docker-compose.ci.yml up --wait --build
go test ./...
BASE_URL=http://localhost go test -tags=e2e ./test/e2e
```

[Local k6 test](test/redis-fallback.js) · 9,500 redirects at 100 req/s, including a 28 s Redis pause. p95 **1.62 ms**, no failed redirects.

[Grafana](http://localhost:3000) · [Prometheus](http://localhost:9090) · [Metrics](docs/monitoring.md) · [Ansible deployment](ansible/README.md)

![Redis cache hits, PostgreSQL fallback and recovery during the redirect test](docs/redis-fallback.png)
