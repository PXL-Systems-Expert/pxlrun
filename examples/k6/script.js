// A small example for registered runs.
//
// Run it through the launcher, with the same CSV file for pxlrun and k6:
//
//   pxlrun -label smoke -kind smoke -tool k6 -k6-csv out/smoke.csv -- \
//       k6 run --out csv=out/smoke.csv -e BASE_URL=https://your-gateway script.js
//
// With --out csv, k6 adds the data points to out/smoke.csv every second; pxlrun reads the live
// numbers of the last 10 seconds from it for every beat, and the numbers of the whole run at the
// end. Keep the file and k6's end-of-test summary: a run without its reports does not count.

import http from 'k6/http';
import { check, sleep } from 'k6';

const BASE_URL = __ENV.BASE_URL || 'https://localhost:8443';

// Every request carries the run ID, so the run shows up in your own traces and logs.
const params = { headers: { 'X-Run-Id': __ENV.RUN_ID || 'not-registered' } };

export const options = {
  vus: 20,
  duration: '30s',
};

export default function () {
  const res = http.get(`${BASE_URL}/healthz`, params);
  check(res, { 'status is 200': (r) => r.status === 200 });
  sleep(0.5 + Math.random());
}
