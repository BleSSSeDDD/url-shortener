import http from 'k6/http';
import { check } from 'k6';
import { Trend } from 'k6/metrics';

const base = __ENV.BASE_URL || 'http://localhost';
const shorten = new Trend('shorten', true);
const first = new Trend('first_redirect', true);
const repeat = new Trend('repeat_redirect', true);

export const options = {
  vus: Number(__ENV.VUS || 10),
  duration: __ENV.DURATION || '30s',
  summaryTrendStats: ['med', 'p(95)', 'p(99)', 'max'],
  thresholds: {
    checks: ['rate==1'],
    http_req_failed: ['rate==0'],
  },
};

function redirect(code, url, metric) {
  const res = http.get(`${base}/r/${code}`, {
    redirects: 0,
    tags: { name: 'GET /r/:code' },
    responseCallback: http.expectedStatuses(302),
  });
  metric.add(res.timings.duration);
  check(res, { 'redirect to original URL': (r) => r.status === 302 && r.headers.Location === url });
}

export default function () {
  const url = `https://example.test/${Date.now()}/${__VU}/${__ITER}`;
  const res = http.post(`${base}/api/v1/shorten`, JSON.stringify({ url }), {
    headers: { 'Content-Type': 'application/json' },
    responseCallback: http.expectedStatuses(201),
  });
  shorten.add(res.timings.duration);
  if (!check(res, { 'code created': (r) => r.status === 201 && !!r.json('code') })) return;

  const code = res.json('code');
  redirect(code, url, first);
  redirect(code, url, repeat);
}
