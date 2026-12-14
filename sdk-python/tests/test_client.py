import atexit
import json
import platform
import re
import threading
import time
import unittest
from datetime import datetime, timedelta, timezone
from decimal import Decimal
from typing import Any, Callable, Dict, List, NamedTuple, Optional, Union

from infooverload import MAX_BATCH_BYTES, Client, Response

UUID_RE = re.compile(r"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[0-9a-f]{4}-[0-9a-f]{12}$")


class Call(NamedTuple):
    url: str
    body: bytes
    headers: Dict[str, str]
    timeout: float
    events: List[Dict[str, Any]]


Reply = Union[Response, Exception]


class FakeTransport:
    """Records requests; ``reply(n)`` decides the response to the nth call (1-based). Default 202."""

    def __init__(self, reply: Optional[Callable[[int], Reply]] = None) -> None:
        self.calls: List[Call] = []
        self.reply = reply or (lambda n: Response(202, {}, ""))
        self.lock = threading.Lock()
        self.called = threading.Event()

    def __call__(self, url, body, headers, timeout):
        with self.lock:
            self.calls.append(Call(url, body, dict(headers), timeout, json.loads(body)))
            n = len(self.calls)
        self.called.set()
        r = self.reply(n)
        if isinstance(r, Exception):
            raise r
        return r

    @property
    def events(self) -> List[Dict[str, Any]]:
        return [e for c in self.calls for e in c.events]


class Base(unittest.TestCase):
    def setUp(self) -> None:
        self.clients: List[Client] = []

    def tearDown(self) -> None:
        for c in self.clients:
            c.shutdown(timeout=5)

    def make(self, reply: Optional[Callable[[int], Reply]] = None, **opts: Any):
        transport = FakeTransport(reply)
        delays: List[float] = []
        kwargs: Dict[str, Any] = dict(flush_on_exit=False, transport=transport, sleep=delays.append)
        kwargs.update(opts)
        client = Client("wk_test", "http://ingest.test/", **kwargs)
        self.clients.append(client)
        return client, transport, delays


class WireFormatTest(Base):
    def test_track_event_shape_and_request(self):
        client, t, _ = self.make(app_version="2.4.0")
        client.track(user_id="u1", event="payment_succeeded", properties={"amount": 49, "plan": "pro"})
        self.assertTrue(client.flush(timeout=5))

        self.assertEqual(len(t.calls), 1)
        call = t.calls[0]
        self.assertEqual(call.url, "http://ingest.test/v1/batch")
        self.assertEqual(call.headers["X-Write-Key"], "wk_test")
        self.assertEqual(call.headers["Content-Type"], "application/json")
        self.assertEqual(call.timeout, 10.0)
        ev = call.events[0]
        self.assertEqual(ev["event_type"], "track")
        self.assertEqual(ev["event_name"], "payment_succeeded")
        self.assertEqual(ev["user_id"], "u1")
        self.assertEqual(ev["anon_id"], "")
        self.assertEqual(ev["session_id"], "")
        self.assertEqual(ev["props"], {"amount": 49, "plan": "pro"})
        self.assertRegex(ev["event_id"], UUID_RE)
        self.assertNotIn("project_id", ev)
        self.assertEqual(
            ev["context"],
            {
                "platform": "python",
                "app_version": "2.4.0",
                "os_version": "Python %s %s" % (platform.python_version(), platform.system()),
                "device_model": "server",
            },
        )

    def test_defaults(self):
        client, t, _ = self.make()
        client.track(anonymous_id="a1", event="cron_ran")
        client.flush(timeout=5)
        ev = t.events[0]
        self.assertEqual((ev["props"], ev["anon_id"], ev["user_id"]), ({}, "a1", ""))
        self.assertEqual(ev["context"]["app_version"], "")

    def test_identify(self):
        client, t, _ = self.make()
        client.identify(user_id="u1", anonymous_id="anon-9", traits={"plan": "team", "trial": None})
        client.identify(user_id="u2")
        client.flush(timeout=5)
        a, b = t.events
        self.assertEqual(
            (a["event_type"], a["event_name"], a["user_id"], a["anon_id"], a["props"]),
            ("identify", "identify", "u1", "anon-9", {"plan": "team", "trial": None}),
        )
        self.assertEqual((b["event_type"], b["user_id"], b["props"]), ("identify", "u2", {}))

    def test_event_id_passthrough(self):
        client, t, _ = self.make()
        client.track(user_id="u1", event="order_paid", event_id="order-123-paid")
        client.flush(timeout=5)
        self.assertEqual(t.events[0]["event_id"], "order-123-paid")

    def test_properties_snapshot_and_rich_values(self):
        client, t, _ = self.make()
        at = datetime(2026, 1, 2, 3, 4, 5, tzinfo=timezone.utc)
        props = {"n": 1, "at": at, "price": Decimal("9.5"), "tags": {"a"}}
        client.track(user_id="u", event="e", properties=props)
        props["n"] = 2
        client.flush(timeout=5)
        self.assertEqual(
            t.events[0]["props"], {"n": 1, "at": "2026-01-02T03:04:05.000Z", "price": 9.5, "tags": ["a"]}
        )

    def test_numeric_user_id(self):
        client, t, _ = self.make()
        client.track(user_id=42, event="x")  # type: ignore[arg-type]
        client.flush(timeout=5)
        self.assertEqual(t.events[0]["user_id"], "42")


class GroupsTest(Base):
    def test_group_and_track_with_groups(self):
        client, t, _ = self.make()
        client.group(user_id="u1", group_type="company", group_key="acme", traits={"name": "Acme Inc", "plan": "pro"})
        client.track(user_id="u1", event="report_exported", groups={"company": "acme", "workspace": "ws_81"})
        client.track(user_id="u1", event="no_groups")
        self.assertTrue(client.flush(timeout=5))
        g, tr, n = t.events
        self.assertEqual(g["event_type"], "group")
        self.assertEqual(g["event_name"], "$group")
        self.assertEqual(g["groups"], {"company": "acme"})
        self.assertEqual(g["props"], {"name": "Acme Inc", "plan": "pro"})
        self.assertEqual(tr["groups"], {"company": "acme", "workspace": "ws_81"})
        self.assertNotIn("groups", n)

    def test_invalid_groups_drop_the_event(self):
        client, t, _ = self.make()
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.group(user_id="u1", group_type="Company", group_key="acme")
            client.group(user_id="u1", group_type="company", group_key="")
            client.group(user_id="u1", group_type="company", group_key="\u00e9" * 101)  # 202 bytes
            client.track(user_id="u1", event="e", groups={k: "1" for k in "abcdef"})
            client.track(user_id="u1", event="e", groups={"company": 7})
            client.track(user_id="u1", event="e", groups=["company"])
            client.group(group_type="company", group_key="acme")  # no person
        self.assertTrue(client.flush(timeout=5))
        self.assertEqual(t.calls, [])
        self.assertEqual(len(logs.records), 7)
        client.group(user_id="u1", group_type="company", group_key="\u00e9" * 100)  # exactly 200 bytes
        self.assertTrue(client.flush(timeout=5))
        self.assertEqual(len(t.events), 1)


class TimestampTest(Base):
    def test_datetime_iso_string_and_epoch(self):
        client, t, _ = self.make()
        client.track(user_id="u", event="a", timestamp=datetime(2026, 11, 20, 10, 0, tzinfo=timezone.utc))
        client.track(user_id="u", event="b", timestamp="2026-11-20T12:30:00+02:00")
        client.track(user_id="u", event="c", timestamp="2026-11-20T08:00:00.250Z")
        client.track(user_id="u", event="d", timestamp=datetime(2026, 11, 20, 7, 0))  # naive = UTC
        client.track(user_id="u", event="e", timestamp=datetime(2026, 11, 20, 6, 0, tzinfo=timezone.utc).timestamp())
        tz = timezone(timedelta(hours=-5))
        client.track(user_id="u", event="f", timestamp=datetime(2026, 11, 20, 0, 0, tzinfo=tz))
        client.flush(timeout=5)
        self.assertEqual(
            [e["time_stamp"] for e in t.events],
            [
                "2026-11-20T10:00:00.000Z",
                "2026-11-20T10:30:00.000Z",
                "2026-11-20T08:00:00.250Z",
                "2026-11-20T07:00:00.000Z",
                "2026-11-20T06:00:00.000Z",
                "2026-11-20T05:00:00.000Z",
            ],
        )

    def test_defaults_to_now(self):
        client, t, _ = self.make()
        before = datetime.now(timezone.utc) - timedelta(milliseconds=1)
        client.track(user_id="u", event="a")
        client.flush(timeout=5)
        ts = datetime.fromisoformat(t.events[0]["time_stamp"].replace("Z", "+00:00"))
        self.assertTrue(before <= ts <= datetime.now(timezone.utc))


class ValidationTest(Base):
    def test_bad_input_is_logged_and_ignored(self):
        client, t, _ = self.make()
        circular: Dict[str, Any] = {}
        circular["self"] = circular
        bad = [
            dict(event="no_ids"),
            dict(user_id="", anonymous_id="  ", event="blank_ids"),
            dict(user_id="u", event=""),
            dict(user_id="u"),
            dict(user_id="u", event=None),
            dict(user_id="u", event="x", properties=[1, 2]),
            dict(user_id="u", event="x", properties="nope"),
            dict(user_id="u", event="x", timestamp="not a date"),
            dict(user_id="u", event="x", timestamp=object()),
            dict(user_id="u", event="x", event_id="x" * 129),
            dict(user_id={"id": 1}, event="x"),
            dict(user_id="u", event="x", properties=circular),
            dict(user_id="u", event="x", properties={"v": float("nan")}),
            dict(user_id="u", event="x", properties={"v": object()}),
        ]
        with self.assertLogs("infooverload", level="WARNING") as logs:
            for kwargs in bad:
                client.track(**kwargs)
            client.identify(user_id="", traits={"a": 1})
            client.identify(traits={"a": 1})
        self.assertTrue(client.flush(timeout=5))
        self.assertEqual(t.calls, [])
        self.assertEqual(len(logs.records), len(bad) + 2)

    def test_requires_write_key_and_endpoint(self):
        with self.assertRaises(ValueError):
            Client("", "http://x", flush_on_exit=False)
        with self.assertRaises(ValueError):
            Client("wk", "", flush_on_exit=False)


class BatchingTest(Base):
    def test_sends_when_flush_at_reached(self):
        client, t, _ = self.make(flush_at=10, flush_interval=60)
        for i in range(9):
            client.track(user_id="u", event="e%d" % i)
        self.assertFalse(t.called.wait(0.2))
        client.track(user_id="u", event="e9")
        self.assertTrue(t.called.wait(5))
        self.assertEqual(len(t.calls[0].events), 10)

    def test_sends_on_flush_interval(self):
        client, t, _ = self.make(flush_interval=0.1)
        client.track(user_id="u", event="e")
        self.assertTrue(t.called.wait(5))
        self.assertEqual(len(t.calls), 1)

    def test_splits_by_event_count(self):
        client, t, _ = self.make(flush_at=500, flush_interval=60)
        # Hold the consumer until everything is queued so the split is deterministic.
        with client._cond:
            for i in range(1100):
                client.track(user_id="u", event="e", properties={"i": i})
        client.flush(timeout=5)
        self.assertEqual([len(c.events) for c in t.calls], [500, 500, 100])
        self.assertEqual([e["props"]["i"] for e in t.events], list(range(1100)))

    def test_splits_by_body_bytes(self):
        client, t, _ = self.make(flush_interval=60)
        blob = "é" * 150_000  # 300 kB of UTF-8 but 150k characters
        with client._cond:
            for i in range(5):
                client.track(user_id="u", event="big", properties={"blob": blob, "i": i})
        client.flush(timeout=5)
        self.assertEqual([len(c.events) for c in t.calls], [3, 2])
        for c in t.calls:
            self.assertLessEqual(len(c.body), MAX_BATCH_BYTES)

    def test_drops_single_oversized_event(self):
        client, t, _ = self.make()
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.track(user_id="u", event="huge", properties={"blob": "x" * MAX_BATCH_BYTES})
        client.track(user_id="u", event="ok")
        client.flush(timeout=5)
        self.assertEqual([e["event_name"] for e in t.events], ["ok"])
        self.assertIn("over the 1 MiB request limit", logs.output[0])

    def test_queue_full_drops_oldest_and_warns_once(self):
        client, t, _ = self.make(max_queue_size=3, flush_at=100, flush_interval=60)
        with self.assertLogs("infooverload", level="WARNING") as logs:
            with client._cond:
                for i in range(6):
                    client.track(user_id="u", event="e%d" % i)
        client.flush(timeout=5)
        self.assertEqual([e["event_name"] for e in t.events], ["e3", "e4", "e5"])
        self.assertEqual(len([m for m in logs.output if "queue full" in m]), 1)

    def test_thread_safety(self):
        client, t, _ = self.make(flush_at=50, flush_interval=60)

        def worker(n: int) -> None:
            for i in range(500):
                client.track(user_id="u%d" % n, event="e", properties={"i": i})

        threads = [threading.Thread(target=worker, args=(n,)) for n in range(8)]
        for th in threads:
            th.start()
        for th in threads:
            th.join()
        self.assertTrue(client.flush(timeout=10))
        ids = [e["event_id"] for e in t.events]
        self.assertEqual(len(ids), 4000)
        self.assertEqual(len(set(ids)), 4000)


class RetryTest(Base):
    def test_retries_5xx_with_backoff_and_same_body(self):
        client, t, delays = self.make(lambda n: Response(503, {}, "") if n <= 2 else Response(202, {}, ""))
        client.track(user_id="u", event="e")
        client.flush(timeout=5)
        self.assertEqual(len(t.calls), 3)
        self.assertEqual(t.calls[2].body, t.calls[0].body)
        self.assertEqual(len(delays), 2)
        self.assertTrue(0.5 <= delays[0] <= 1.0, delays)
        self.assertTrue(1.0 <= delays[1] <= 2.0, delays)

    def test_retries_429_and_honors_retry_after(self):
        client, t, delays = self.make(
            lambda n: Response(429, {"retry-after": "3"}, "") if n == 1 else Response(202, {}, "")
        )
        client.track(user_id="u", event="e")
        client.flush(timeout=5)
        self.assertEqual(len(t.calls), 2)
        self.assertEqual(delays, [3.0])

    def test_retries_network_errors(self):
        client, t, _ = self.make(lambda n: OSError("connection refused") if n == 1 else Response(202, {}, ""))
        client.track(user_id="u", event="e")
        client.flush(timeout=5)
        self.assertEqual(len(t.calls), 2)

    def test_gives_up_after_max_retries(self):
        client, t, delays = self.make(lambda n: Response(500, {}, ""), max_retries=3)
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.track(user_id="u", event="e")
            self.assertTrue(client.flush(timeout=5))
        self.assertEqual(len(t.calls), 4)
        for i, d in enumerate(delays):
            self.assertTrue(0.5 * 2**i <= d <= 2**i, delays)
        self.assertIn("giving up on 1 events after 4 attempts (HTTP 500", logs.output[-1])

    def test_drops_batch_on_400(self):
        client, t, delays = self.make(
            lambda n: Response(400, {}, "event 0: event_name is required") if n == 1 else Response(202, {}, "")
        )
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.track(user_id="u", event="a")
            client.flush(timeout=5)
        self.assertEqual((len(t.calls), delays), (1, []))
        self.assertIn("rejected 1 events (HTTP 400: event 0: event_name is required)", logs.output[0])
        client.track(user_id="u", event="b")
        client.flush(timeout=5)
        self.assertEqual(len(t.calls), 2)

    def test_warns_about_events_dropped_as_too_old(self):
        client, _, _ = self.make(lambda n: Response(202, {"X-Events-Dropped": "1"}, ""))
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.track(user_id="u", event="old", timestamp="2020-01-01T00:00:00Z")
            client.flush(timeout=5)
        self.assertIn("server dropped 1 of 1 events", logs.output[0])


class FlushShutdownTest(Base):
    def test_flush_with_nothing_queued(self):
        client, t, _ = self.make()
        self.assertTrue(client.flush(timeout=1))
        self.assertEqual(t.calls, [])

    def test_flush_timeout(self):
        gate = threading.Event()

        def slow(n: int) -> Response:
            gate.wait(5)
            return Response(202, {}, "")

        client, t, _ = self.make(slow)
        client.track(user_id="u", event="e")
        start = time.monotonic()
        self.assertFalse(client.flush(timeout=0.1))
        self.assertLess(time.monotonic() - start, 2)
        gate.set()
        self.assertTrue(client.flush(timeout=5))

    def test_shutdown_flushes_stops_thread_and_ignores_later_calls(self):
        client, t, _ = self.make()
        client.track(user_id="u", event="a")
        client.shutdown()
        self.assertEqual(len(t.calls), 1)
        self.assertFalse(client._thread is not None and client._thread.is_alive())
        with self.assertLogs("infooverload", level="WARNING") as logs:
            client.track(user_id="u", event="late")
        self.assertIn("after shutdown", logs.output[0])
        client.flush(timeout=1)
        self.assertEqual(len(t.calls), 1)

    def test_context_manager(self):
        t = FakeTransport()
        with Client("wk", "http://x", transport=t, flush_on_exit=False) as client:
            client.track(user_id="u", event="a")
        self.assertEqual(len(t.calls), 1)

    def test_atexit_registration(self):
        registered: List[Any] = []
        unregistered: List[Any] = []
        orig_reg, orig_unreg = atexit.register, atexit.unregister
        atexit.register = registered.append  # type: ignore[assignment]
        atexit.unregister = unregistered.append  # type: ignore[assignment]
        try:
            client = Client("wk", "http://x", transport=FakeTransport())
            self.assertEqual(registered, [client.shutdown])
            client.shutdown()
            self.assertEqual(unregistered, [client.shutdown])
            Client("wk", "http://x", transport=FakeTransport(), flush_on_exit=False)
            self.assertEqual(len(registered), 1)
        finally:
            atexit.register, atexit.unregister = orig_reg, orig_unreg

    def test_send_false_sends_nothing(self):
        client, t, _ = self.make(send=False)
        client.track(user_id="u", event="a")
        self.assertTrue(client.flush(timeout=1))
        self.assertEqual(t.calls, [])


if __name__ == "__main__":
    unittest.main()
