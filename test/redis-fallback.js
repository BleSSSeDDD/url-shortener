import http from 'k6/http';
import { check } from 'k6';

// Pause Redis for 28 s after 30 s of traffic, then resume it before the test ends.
const base = __ENV.BASE_URL || 'http://localhost';

export const options = {
  scenarios: {
    reads: {
      executor: 'constant-arrival-rate', rate: 100, duration: '95s',
      timeUnit: '1s', preAllocatedVUs: 25, maxVUs: 40,
    },
  },
  thresholds: { checks: ['rate==1'], dropped_iterations: ['count==0'] },
};

export function setup() {
  const url = 'https://example.test/monitor';
  const res = http.post(`${base}/api/v1/shorten`, JSON.stringify({ url }), {
    headers: { 'Content-Type': 'application/json' },
  });
  return { code: res.json('code'), url };
}

export default function ({ code, url }) {
  const res = http.get(`${base}/r/${code}`, {
    redirects: 0,
    responseCallback: http.expectedStatuses(302),
  });
  check(res, { 'correct redirect': (r) => r.status === 302 && r.headers.Location === url });
}
