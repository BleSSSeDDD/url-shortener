# URL Shortener

Go service with a web form and a JSON API. Links live in PostgreSQL, Redis caches redirects.

```sh
cp .env.example .env
docker compose up -d
curl -H 'Content-Type: application/json' -d '{"url":"https://example.com"}' http://localhost/api/v1/shorten
```

Open [localhost](http://localhost) or follow `/r/{code}` from the response.
Check readiness at [`/health`](http://localhost/health).

Compose pulls a prebuilt server. To build the local checkout and run the tests with Go 1.25.3+:

```sh
docker compose -f docker-compose.yml -f docker-compose.ci.yml up -d --build
go test ./...
BASE_URL=http://localhost go test -tags=e2e ./test/e2e
```

`k6 run test/load.js` · Local Go API, 10 VUs/30s · 3,248 req/s, p95 4.60ms, 0/97,461 errors.
Redirect p95 (first/repeat) 1.98/0.86ms.

[Grafana](http://localhost:3000) · [Prometheus](http://localhost:9090) · [Metrics](docs/monitoring.md) · [Ansible deployment](ansible/README.md)

![URL Shortener interface](https://github.com/user-attachments/assets/4f109b36-a331-40de-bbf8-f9e7c299933a)
