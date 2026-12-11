// Pass/fail criteria. A failed threshold makes `k6 run` exit non-zero, so these also work in CI.
export const ingestThresholds = {
  ingest_accepted: ["rate>0.995"], // at least 99.5% of requests answered 202
  ingest_5xx: ["count==0"], // the gateway/ingestors/Kafka never fail under this load
  "http_req_duration{name:POST /v1/batch}": ["p(95)<300", "p(99)<800"],
  http_req_failed: ["rate<0.005"],
};
