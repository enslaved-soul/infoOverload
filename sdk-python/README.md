# infooverload (Python)

Server-side Python SDK for [infoOverload](https://github.com/enslaved-soul/infoOverload), a self-hosted product analytics engine. Send events from your backend (payments, signups, cron jobs) to your own ingest gateway. Python 3.9+, standard library only, typed.

```sh
pip install infooverload
```

## Init

```python
import os
from infooverload import Client

analytics = Client(
    os.environ["INFOOVERLOAD_WRITE_KEY"],   # Dashboard → Settings → API keys
    "https://ingest.example.com",           # your nginx gateway (http://localhost:8082 locally)
    app_version="1.8.0",
)
```

Create one client per process and reuse it; it is thread-safe. Events are sent from a background thread that starts with the first event. With a pre-forking server (gunicorn `--preload`, uWSGI), create the client in each worker, after the fork.

## Track

A server has no "current user", so every call says who it is about: `user_id`, `anonymous_id`, or both.

```python
analytics.track(
    user_id="user-42",
    event="payment_succeeded",
    properties={"amount": 49, "currency": "USD", "plan": "pro"},
)

# Idempotent: the backend skips duplicate event ids, so a retried job can't count twice.
analytics.track(user_id="user-42", event="invoice_paid", event_id=f"invoice-{invoice.id}-paid")
```

`track()` only queues the event: no I/O. Bad input (no id, empty event name, a timestamp that doesn't parse, properties that can't be serialized, NaN) is logged and ignored, never raised. `datetime`, `date`, `Decimal`, `UUID` and `set` property values are converted.

## Identify

Sets properties of a person. Keys you leave out keep their values; `None` clears one. They show up as `user.<key>` in every report.

```python
analytics.identify(user_id="user-42", traits={"plan": "team", "company": "Acme", "trial_ends": None})
```

Pass `anonymous_id` as well (e.g. the id the web SDK gave the visitor before signup) to link that anonymous id to the user, so their earlier anonymous events count as theirs:

```python
analytics.identify(user_id="user-42", anonymous_id=request.json["anonymousId"], traits={"plan": "free"})
```

## Groups

For B2B products: tell infoOverload which company (or team, workspace...) a person belongs to, and the dashboard can count companies instead of people and break down by company properties.

```python
# Set the company's properties (and record that user-42 is in it). None clears a property.
analytics.group(user_id="user-42", group_type="company", group_key="acme",
                traits={"name": "Acme Inc", "plan": "enterprise", "seats": 40})

# Events count toward a company when they carry it. Server-side there's no device to remember it, so pass it:
analytics.track(user_id="user-42", event="invoice_paid", groups={"company": "acme"}, properties={"amount": 990})
```

Group types are lowercase letters, digits and `_` (`company`, `team_space`), up to 5 per event; keys are up to 200 bytes. An event with an invalid group is logged and ignored, so it never lands in the wrong group. If your browser or mobile app already calls `group()`, its events carry the group on their own; the server can still set the company's traits.

## Timestamps and backfills

`timestamp` defaults to now. Pass a `datetime`, an ISO 8601 string (`"2026-11-20T10:00:00Z"`) or Unix epoch seconds to keep an event's real time, for delayed jobs or backfills. Naive datetimes and strings without an offset are taken as UTC.

```python
for order in recent_orders:
    analytics.track(user_id=order.user_id, event="order_placed", timestamp=order.created_at, event_id=f"order-{order.id}")
analytics.flush()
```

The server keeps events up to 30 days old by default (`INGEST_MAX_EVENT_AGE`) and drops older ones; the SDK logs how many. Load older history through the dashboard's import instead (**Settings → Import**).

## Serverless functions

Background threads are frozen as soon as your handler returns, so send before returning:

```python
def handler(event, context):
    analytics.track(user_id=event["user_id"], event="webhook_received")
    analytics.flush()
    return {"statusCode": 200}
```

`flush(timeout=None)` blocks until everything queued so far is delivered, rejected by the server, or out of retries. It returns `False` if `timeout` seconds pass first.

## Shutdown

```python
analytics.shutdown()  # flush, then stop the background thread (also available as close())

with Client(write_key, endpoint) as analytics:  # or as a context manager
    analytics.track(user_id="u1", event="job_finished")
```

`shutdown()` runs automatically at interpreter exit (`atexit`); turn that off with `flush_on_exit=False`. It doesn't run on `os._exit()` or `kill -9`.

## Options

| Option | Default | |
|---|---|---|
| `write_key` | required | Project write key. |
| `endpoint` | required | Ingest gateway base URL. |
| `flush_at` | `50` | Send once this many events are queued (max 500). |
| `flush_interval` | `5.0` | Send queued events at least this often, in seconds. |
| `max_queue_size` | `10000` | Events held in memory; beyond this the oldest are dropped (logged once). |
| `max_retries` | `5` | Retries per batch on 429, 5xx, timeouts and network errors, with exponential backoff and jitter (1 s, 2 s, 4 s... up to 30 s). |
| `timeout` | `10.0` | Per-request timeout, in seconds. |
| `app_version` | `""` | Stored as `context.app_version`. |
| `debug` | `False` | Log every send (sets the `infooverload` logger to DEBUG). Warnings are logged regardless. |
| `flush_on_exit` | `True` | Register `shutdown()` with `atexit`. |
| `send` | `True` | `False` validates events but sends nothing (tests, local dev). |
| `transport` | `urllib` | `transport(url, body, headers, timeout) -> Response`, to swap the HTTP layer. |

Messages go to the standard `logging` logger named `infooverload`.

## Delivery

- Events go to `POST <endpoint>/v1/batch` with the write key in the `X-Write-Key` header, in batches of up to 500 events and 1 MiB. A single event over 1 MiB is dropped with a warning.
- A batch the server rejects for good (4xx other than 429, e.g. a revoked key) is dropped and logged; it isn't retried.
- Events are held in memory only: a crash loses what hasn't been sent.
- Every event carries `context.platform = "python"`, `os_version` like `Python 3.12.4 Linux`, `device_model = "server"`.

## Development

```sh
PYTHONPATH=src python -m unittest discover -s tests
```

MIT licensed.
