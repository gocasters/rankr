// k6 load test for GET /v1/leaderboard/public/:project_id
// Usage: BASE_URL=http://127.0.0.1:80 PROJECT_ID=1028435569 k6 run scripts/k6-public-leaderboard.js
import http from 'k6/http';
import { check, sleep } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'http://127.0.0.1:8088';
const PROJECT_ID = __ENV.PROJECT_ID || '1';
const PAGE_SIZE = __ENV.PAGE_SIZE || '10';

export const options = {
  stages: [
    { duration: '30s', target: 20 },
    { duration: '1m', target: 50 },
    { duration: '30s', target: 100 },
    { duration: '30s', target: 0 },
  ],
  thresholds: {
    http_req_failed: ['rate<0.01'],       // < 1% errors
    http_req_duration: ['p(95)<2000'],    // 95% of requests under 2000ms
  },
};

export default function () {
  const url = `${BASE_URL}/v1/leaderboard/public/${PROJECT_ID}?page_size=${PAGE_SIZE}`;
  const res = http.get(url);

  let hasRows = false;
  if (res.status === 200) {
    try {
      hasRows = res.json() && Array.isArray(res.json().rows) && res.json().rows.length > 0;
    } catch {}
  }

  check(res, {
    'status is 200': (r) => r.status === 200,
    'rows non-empty': () => hasRows,
  });

  sleep(0.2);
}
