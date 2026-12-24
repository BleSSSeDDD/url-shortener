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

`k6 run test/load.js` · Local API, 10 VUs, median of 7 runs vs `5729a10`.
First redirect p95 2.36→0.93 ms, creation 5.49→5.54 ms.

[Grafana](http://localhost:3000) · [Prometheus](http://localhost:9090) · [Metrics](docs/monitoring.md) · [Ansible deployment](ansible/README.md)

![URL Shortener interface](https://github.com/user-attachments/assets/4f109b36-a331-40de-bbf8-f9e7c299933a)
