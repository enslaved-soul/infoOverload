# @infooverload/node

Server-side Node.js SDK for [infoOverload](https://github.com/enslaved-soul/infoOverload), a self-hosted product analytics engine. Send events from your backend (payments, signups, cron jobs) to your own ingest gateway. Node 18+, no dependencies, ESM and CommonJS.

```sh
npm i @infooverload/node
```

## Init

```ts
import { InfoOverload } from "@infooverload/node";

const analytics = new InfoOverload({
  writeKey: process.env.INFOOVERLOAD_WRITE_KEY!, // Dashboard → Settings → API keys
  endpoint: "https://ingest.example.com",       // your nginx gateway (http://localhost:8082 locally)
  appVersion: "1.8.0",
});
```

Create one client per process and reuse it.

## Track

A server has no "current user", so every call says who it is about: `userId`, `anonymousId`, or both.

```ts
analytics.track({
  userId: "user-42",
  event: "payment_succeeded",
  properties: { amount: 49, currency: "USD", plan: "pro" },
});

// Idempotent: the backend skips duplicate event ids, so a retried job can't count twice.
analytics.track({ userId: "user-42", event: "invoice_paid", eventId: `invoice-${invoice.id}-paid` });
```

`track()` only queues the event: no I/O, safe on hot paths. Bad input (no id, empty event name, a timestamp that doesn't parse, properties that can't be serialized) is logged and ignored, never thrown.

## Identify

Sets properties of a person. Keys you leave out keep their values; `null` clears one. They show up as `user.<key>` in every report.

```ts
analytics.identify({ userId: "user-42", traits: { plan: "team", company: "Acme", trial_ends: null } });
```

Pass `anonymousId` as well (e.g. the id the web SDK gave the visitor before signup) to link that anonymous id to the user, so their earlier anonymous events count as theirs:

```ts
analytics.identify({ userId: "user-42", anonymousId: req.body.anonymousId, traits: { plan: "free" } });
```

## Groups

For B2B products: tell infoOverload which company (or team, workspace...) a person belongs to, and the dashboard can count companies instead of people and break down by company properties.

```ts
// Set the company's properties (and record that user-42 is in it). `null` clears a property.
analytics.group({ userId: "user-42", groupType: "company", groupKey: "acme", traits: { name: "Acme Inc", plan: "enterprise", seats: 40 } });

// Events count toward a company when they carry it. Server-side there's no device to remember it, so pass it:
analytics.track({ userId: "user-42", event: "invoice_paid", groups: { company: "acme" }, properties: { amount: 990 } });
```

Group types are lowercase letters, digits and `_` (`company`, `team_space`), up to 5 per event; keys are up to 200 bytes. An event with an invalid group is logged and ignored, so it never lands in the wrong group. If your browser or mobile app already calls `group()`, its events carry the group on their own; the server can still set the company's traits.

## Timestamps and backfills

`timestamp` defaults to now. Pass a `Date`, an ISO 8601 string with a timezone (`"2026-11-20T10:00:00Z"`) or epoch milliseconds to keep an event's real time, for delayed jobs or backfills:

```ts
for (const order of recentOrders) {
  analytics.track({ userId: order.userId, event: "order_placed", timestamp: order.createdAt, eventId: `order-${order.id}` });
}
await analytics.flush();
```

The server keeps events up to 30 days old by default (`INGEST_MAX_EVENT_AGE`) and drops older ones; the SDK logs how many. Load older history through the dashboard's import instead (**Settings → Import**).

## Serverless functions

The process may be frozen as soon as your handler returns, so send before returning:

```ts
export async function handler(event) {
  analytics.track({ userId: event.userId, event: "webhook_received" });
  await analytics.flush();
  return { statusCode: 200 };
}
```

`flush()` resolves once everything queued so far is delivered, rejected by the server, or out of retries. It never rejects.

## Shutdown

```ts
process.on("SIGTERM", async () => {
  await analytics.shutdown(); // flush, then stop the timer
  process.exit(0);
});
```

By default the client also flushes when Node's event loop empties (`beforeExit`), so short scripts and cron jobs send their events without extra code. That hook does not run on `process.exit()` or signals; call `shutdown()` there. Turn it off with `flushOnExit: false`.

## Options

| Option | Default | |
|---|---|---|
| `writeKey` | required | Project write key. |
| `endpoint` | required | Ingest gateway base URL. |
| `flushAt` | `50` | Send once this many events are queued (max 500). |
| `flushInterval` | `5000` | Send queued events at least this often, in ms. |
| `maxQueueSize` | `10000` | Events held in memory; beyond this the oldest are dropped (logged once). |
| `maxRetries` | `5` | Retries per batch on 429, 5xx, timeouts and network errors, with exponential backoff and jitter (1 s, 2 s, 4 s... up to 30 s). |
| `timeout` | `10000` | Per-request timeout, in ms. |
| `appVersion` | `""` | Stored as `context.app_version`. |
| `debug` | `false` | Log every send. Warnings (dropped events, bad input) are logged regardless. |
| `flushOnExit` | `true` | Flush on `beforeExit`. |
| `logger` | `console` | Object with `debug` and `warn` methods. |
| `fetch` | global `fetch` | Custom HTTP implementation. |

## Delivery

- Events go to `POST <endpoint>/v1/batch` with the write key in the `X-Write-Key` header, in batches of up to 500 events and 1 MiB. A single event over 1 MiB is dropped with a warning.
- A batch the server rejects for good (4xx other than 429, e.g. a revoked key) is dropped and logged; it isn't retried.
- Events are held in memory only: a crash or `kill -9` loses what hasn't been sent.
- Every event carries `context.platform = "node"`, `os_version` like `Node 22.3.0 linux`, `device_model = "server"`.

MIT licensed.
