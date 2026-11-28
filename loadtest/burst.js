// One client (one API key) sends a burst through the load balancer.
//   k6 run -e LIMIT=10 -e BACKEND=redis loadtest/burst.js
// Redis backend: allowed == LIMIT. Memory backend: allowed ~ 3 x LIMIT.
import http from 'k6/http';
import { Counter } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'http://localhost:8080';
const LIMIT = Number(__ENV.LIMIT || 10);
const BACKEND = __ENV.BACKEND || 'redis';

const allowed = new Counter('allowed');
const denied = new Counter('denied');
const other = new Counter('other_status');

export const options = {
  scenarios: {
    burst: { executor: 'shared-iterations', vus: 10, iterations: LIMIT * 6, maxDuration: '20s' },
  },
  thresholds: {
    // the claim under test
    allowed: BACKEND === 'redis' ? [`count<=${LIMIT}`] : [`count>${LIMIT}`],
    other_status: ['count==0'],
    http_req_duration: ['p(95)<100'],
  },
};

export default function () {
  const res = http.get(`${BASE}/api/hello`, { headers: { 'X-API-Key': 'k6-demo-key' } });
  if (res.status === 200) allowed.add(1);
  else if (res.status === 429) denied.add(1);
  else other.add(1);
}
