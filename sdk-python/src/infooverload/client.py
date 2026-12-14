"""Server-side client for the infoOverload ingestion API (POST /v1/batch)."""

from __future__ import annotations

import atexit
import json
import logging
import platform
import random
import re
import threading
import time
import urllib.error
import urllib.request
import uuid
from collections import deque
from datetime import date, datetime, timezone
from decimal import Decimal
from typing import Any, Callable, Deque, List, Mapping, NamedTuple, Optional, Tuple, Union

__version__ = "0.1.0"

#: Limits enforced by the ingestor (ingestor/internal/api/handler.go).
MAX_BATCH_EVENTS = 500
MAX_BATCH_BYTES = 1 << 20
MAX_EVENT_ID_LENGTH = 128
#: Group limits, as the ingestor applies them (ingestor/internal/event/event.go).
MAX_GROUPS = 5
_MAX_GROUP_KEY_BYTES = 200
_GROUP_TYPE = re.compile(r"[a-z][a-z0-9_]{0,31}")

_BASE_RETRY_SECONDS = 1.0
_MAX_RETRY_SECONDS = 30.0

logger = logging.getLogger("infooverload")

#: A datetime (naive ones are taken as UTC), an ISO 8601 string, or Unix epoch seconds.
Timestamp = Union[datetime, str, int, float]


class Response(NamedTuple):
    status: int
    headers: Mapping[str, str]
    body: str


#: transport(url, body, headers, timeout_seconds) -> Response. Raise on network errors and timeouts.
Transport = Callable[[str, bytes, Mapping[str, str], float], Response]


def urllib_transport(url: str, body: bytes, headers: Mapping[str, str], timeout: float) -> Response:
    """Default transport, standard library only."""
    req = urllib.request.Request(url, data=body, headers=dict(headers), method="POST")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            text = resp.read().decode("utf-8", "replace")
            return Response(resp.status, dict(resp.headers.items()), text)
    except urllib.error.HTTPError as err:
        try:
            text = err.read().decode("utf-8", "replace")
        except Exception:
            text = ""
        return Response(err.code, dict(err.headers.items()) if err.headers else {}, text)


class Client:
    """Queues events in memory and sends them in batches from a background thread. Thread-safe.

    ``track`` and ``identify`` never do I/O and never raise on bad input: they log a warning and ignore the call.
    Call ``flush()`` before a serverless handler returns, and ``shutdown()`` when the process stops (done for
    you at interpreter exit unless ``flush_on_exit=False``).
    """

    def __init__(
        self,
        write_key: str,
        endpoint: str,
        *,
        flush_at: int = 50,
        flush_interval: float = 5.0,
        max_queue_size: int = 10000,
        max_retries: int = 5,
        timeout: float = 10.0,
        app_version: str = "",
        debug: bool = False,
        send: bool = True,
        flush_on_exit: bool = True,
        transport: Optional[Transport] = None,
        sleep: Optional[Callable[[float], None]] = None,
    ) -> None:
        if not write_key:
            raise ValueError("infooverload: write_key is required")
        if not endpoint:
            raise ValueError("infooverload: endpoint is required")

        self._write_key = write_key
        self._url = endpoint.rstrip("/") + "/v1/batch"
        self._flush_at = max(1, min(int(flush_at), MAX_BATCH_EVENTS))
        self._flush_interval = max(0.0, float(flush_interval))
        self._max_queue_size = max(1, int(max_queue_size))
        self._max_retries = max(0, int(max_retries))
        self._timeout = float(timeout)
        self._send = send
        self._transport: Transport = transport or urllib_transport
        self._sleep: Callable[[float], None] = sleep or time.sleep
        self._context = {
            "platform": "python",
            "app_version": app_version or "",
            "os_version": "Python %s %s" % (platform.python_version(), platform.system()),
            "device_model": "server",
        }

        if debug:
            logger.setLevel(logging.DEBUG)
            if not logger.hasHandlers():  # nothing configured (not even the root logger): print to stderr
                logger.addHandler(logging.StreamHandler())

        self._cond = threading.Condition()
        self._queue: Deque[bytes] = deque()
        self._in_flight = 0
        self._enqueued = 0  # events ever accepted into the queue
        self._done = 0  # of those, how many were sent, rejected, given up on or evicted
        self._flush_target = 0  # flush() callers are waiting until _done reaches this
        self._closed = False
        self._stopping = False
        self._overflow_logged = False
        self._thread: Optional[threading.Thread] = None

        if flush_on_exit:
            atexit.register(self.shutdown)

    # ---- public API ----

    def track(
        self,
        *,
        event: str = "",
        user_id: Optional[str] = None,
        anonymous_id: Optional[str] = None,
        properties: Optional[Mapping[str, Any]] = None,
        timestamp: Optional[Timestamp] = None,
        event_id: Optional[str] = None,
        groups: Optional[Mapping[str, str]] = None,
    ) -> None:
        """Records an event for a person. One of ``user_id`` / ``anonymous_id`` is required.

        ``groups`` are the groups the event counts toward, by type (``{"company": "acme"}``), so reports can count
        companies instead of people.
        """
        if not isinstance(event, str) or not event.strip():
            logger.warning("infooverload: track: `event` must be a non-empty string; ignoring")
            return
        g = _clean_groups("track", groups)
        if g is False:
            return
        self._build("track", event, user_id, anonymous_id, properties, timestamp, event_id, g)

    def group(
        self,
        *,
        group_type: str = "",
        group_key: str = "",
        traits: Optional[Mapping[str, Any]] = None,
        user_id: Optional[str] = None,
        anonymous_id: Optional[str] = None,
        timestamp: Optional[Timestamp] = None,
        event_id: Optional[str] = None,
    ) -> None:
        """Puts a person in a group (a company, team or workspace) and sets the group's properties.

        ``group_type`` is lowercase letters, digits and ``_`` (e.g. ``"company"``); ``group_key`` is your id for the
        group (at most 200 bytes). ``traits`` work like person properties: ``None`` clears one. Events only count
        toward a group when they carry it, so also pass ``groups`` to ``track()`` for that person's events.
        """
        g = _clean_groups("group", {group_type: group_key})
        if not g:
            return
        self._build("group", "$group", user_id, anonymous_id, traits, timestamp, event_id, g)

    def identify(
        self,
        *,
        user_id: str = "",
        traits: Optional[Mapping[str, Any]] = None,
        anonymous_id: Optional[str] = None,
        timestamp: Optional[Timestamp] = None,
        event_id: Optional[str] = None,
    ) -> None:
        """Sets person properties (``None`` clears one; keys left out keep their values).

        Passing ``anonymous_id`` links that anonymous id to the user, so their earlier anonymous events count as theirs.
        """
        if not _normalize_id(user_id):
            logger.warning("infooverload: identify: `user_id` is required; ignoring")
            return
        self._build("identify", "identify", user_id, anonymous_id, traits, timestamp, event_id)

    def flush(self, timeout: Optional[float] = None) -> bool:
        """Blocks until everything queued so far is sent, rejected by the server or out of retries.

        Returns False if ``timeout`` (seconds) passed first.
        """
        deadline = None if timeout is None else time.monotonic() + timeout
        with self._cond:
            target = self._enqueued
            if self._done >= target:
                return True
            self._flush_target = max(self._flush_target, target)
            self._cond.notify_all()
            while self._done < target:
                if self._thread is None or not self._thread.is_alive():
                    return False
                wait = 0.5
                if deadline is not None:
                    remaining = deadline - time.monotonic()
                    if remaining <= 0:
                        return False
                    wait = min(wait, remaining)
                self._cond.wait(wait)
            return True

    def shutdown(self, timeout: Optional[float] = None) -> None:
        """Flushes, then stops the background thread. Later track/identify calls are ignored."""
        with self._cond:
            self._closed = True
        try:
            atexit.unregister(self.shutdown)
        except Exception:
            pass
        self.flush(timeout)
        with self._cond:
            self._stopping = True
            self._cond.notify_all()
            thread = self._thread
        if thread is not None and thread is not threading.current_thread():
            thread.join(timeout)

    close = shutdown

    def __enter__(self) -> "Client":
        return self

    def __exit__(self, *exc: object) -> None:
        self.shutdown()

    # ---- building events ----

    def _build(
        self,
        event_type: str,
        name: str,
        user_id: Any,
        anonymous_id: Any,
        props: Any,
        timestamp: Any,
        event_id: Any,
        groups: Optional[Mapping[str, str]] = None,
    ) -> None:
        if self._closed:
            logger.warning("infooverload: %s called after shutdown(); ignoring", event_type)
            return
        uid = _normalize_id(user_id)
        aid = _normalize_id(anonymous_id)
        if uid is None or aid is None:
            logger.warning("infooverload: %s: user_id and anonymous_id must be strings; ignoring %r", event_type, name)
            return
        if not uid and not aid:
            logger.warning("infooverload: %s: user_id or anonymous_id is required; ignoring %r", event_type, name)
            return
        if props is not None and not isinstance(props, Mapping):
            logger.warning("infooverload: %s: properties must be a dict; ignoring %r", event_type, name)
            return
        ts = _iso_time(timestamp)
        if ts is None:
            logger.warning("infooverload: %s: invalid timestamp %r; ignoring %r", event_type, timestamp, name)
            return
        if event_id is None or event_id == "":
            eid = str(uuid.uuid4())
        elif isinstance(event_id, str) and len(event_id) <= MAX_EVENT_ID_LENGTH:
            eid = event_id
        else:
            logger.warning(
                "infooverload: %s: event_id must be a string of at most %d characters; ignoring %r",
                event_type,
                MAX_EVENT_ID_LENGTH,
                name,
            )
            return

        payload = {
            "event_id": eid,
            "event_type": event_type,
            "event_name": name,
            "time_stamp": ts,
            "user_id": uid,
            "anon_id": aid,
            "session_id": "",
            "context": self._context,
            "props": dict(props) if props is not None else {},
        }
        if groups:
            payload["groups"] = dict(groups)
        try:
            data = json.dumps(
                payload, separators=(",", ":"), ensure_ascii=False, allow_nan=False, default=_json_default
            ).encode("utf-8")
        except Exception as err:  # unserializable value, circular reference, NaN, non-string key...
            logger.warning("infooverload: could not serialize %r (%s); ignoring", name, err)
            return
        if len(data) + 2 > MAX_BATCH_BYTES:
            logger.warning(
                "infooverload: %r is %d bytes, over the 1 MiB request limit; dropping it", name, len(data)
            )
            return
        self._enqueue(data, name, eid)

    def _enqueue(self, data: bytes, name: str, eid: str) -> None:
        if not self._send:
            logger.debug("infooverload: send=False, not sending %s %s", name, eid)
            return
        with self._cond:
            if self._closed:
                return
            self._queue.append(data)
            self._enqueued += 1
            if len(self._queue) > self._max_queue_size:
                self._queue.popleft()
                self._done += 1
                if not self._overflow_logged:
                    self._overflow_logged = True
                    logger.warning(
                        "infooverload: queue full (%d events), dropping the oldest. Is the endpoint reachable?",
                        self._max_queue_size,
                    )
            self._ensure_thread()
            self._cond.notify_all()
        logger.debug("infooverload: queued %s %s", name, eid)

    def _ensure_thread(self) -> None:
        # Started lazily (and restarted if gone, e.g. in a forked worker) so creating a client is cheap.
        if self._thread is None or not self._thread.is_alive():
            self._thread = threading.Thread(target=self._run, name="infooverload-consumer", daemon=True)
            self._thread.start()

    # ---- consumer thread ----

    def _run(self) -> None:
        deadline: Optional[float] = None  # when the oldest queued event is due by the flush interval
        while True:
            with self._cond:
                while True:
                    if not self._queue:
                        deadline = None
                        if self._stopping:
                            return
                        self._cond.wait()
                        continue
                    now = time.monotonic()
                    if deadline is None:
                        deadline = now + self._flush_interval
                    if (
                        len(self._queue) >= self._flush_at
                        or self._done < self._flush_target
                        or self._stopping
                        or now >= deadline
                    ):
                        break
                    self._cond.wait(deadline - now)
                batch = self._take_batch()
                self._in_flight = len(batch)
                deadline = None
            try:
                self._send_with_retry(batch)
            except Exception:
                logger.exception("infooverload: unexpected error sending %d events; dropping them", len(batch))
            with self._cond:
                self._in_flight = 0
                self._done += len(batch)
                if not self._queue:
                    self._overflow_logged = False
                self._cond.notify_all()

    def _take_batch(self) -> List[bytes]:
        batch: List[bytes] = []
        size = 2  # [ ]
        while self._queue and len(batch) < MAX_BATCH_EVENTS:
            nxt = size + len(self._queue[0]) + (1 if batch else 0)
            if batch and nxt > MAX_BATCH_BYTES:
                break
            size = nxt
            batch.append(self._queue.popleft())
        return batch

    def _send_with_retry(self, batch: List[bytes]) -> None:
        body = b"[" + b",".join(batch) + b"]"
        attempt = 0
        while True:
            kind, reason, dropped, retry_after = self._post(body)
            if kind == "ok":
                logger.debug("infooverload: sent %d events", len(batch))
                if dropped:
                    logger.warning(
                        "infooverload: server dropped %d of %d events as older than its max event age "
                        "(INGEST_MAX_EVENT_AGE, 30 days by default)",
                        dropped,
                        len(batch),
                    )
                return
            if kind == "drop":
                logger.warning("infooverload: server rejected %d events (%s); dropping them", len(batch), reason)
                return
            if attempt >= self._max_retries:
                logger.warning(
                    "infooverload: giving up on %d events after %d attempts (%s)", len(batch), attempt + 1, reason
                )
                return
            backoff = min(_BASE_RETRY_SECONDS * 2**attempt, _MAX_RETRY_SECONDS) * random.uniform(0.5, 1.0)
            delay = min(max(backoff, retry_after), _MAX_RETRY_SECONDS)
            logger.debug("infooverload: send failed (%s), retrying in %.1fs", reason, delay)
            self._sleep(delay)
            attempt += 1

    def _post(self, body: bytes) -> Tuple[str, str, int, float]:
        headers = {
            "Content-Type": "application/json",
            "X-Write-Key": self._write_key,
            "User-Agent": "infooverload-python/" + __version__,
        }
        try:
            resp = self._transport(self._url, body, headers, self._timeout)
        except Exception as err:
            return "retry", "network error: %s" % (err,), 0, 0.0
        if 200 <= resp.status < 300:
            return "ok", "", _int(_header(resp.headers, "X-Events-Dropped")), 0.0
        text = (resp.body or "").strip()[:200]
        reason = "HTTP %d%s" % (resp.status, ": " + text if text else "")
        if resp.status == 429 or resp.status >= 500:
            return "retry", reason, 0, float(_int(_header(resp.headers, "Retry-After")))
        return "drop", reason, 0, 0.0


# ---- helpers ----


def _clean_groups(method: str, groups: Any) -> Union[Mapping[str, str], None, bool]:
    """The validated groups; None for none; False (after a warning) if any entry is invalid, to drop the event."""
    if groups is None:
        return None
    if not isinstance(groups, Mapping):
        logger.warning("infooverload: %s: groups must be a dict like {'company': 'acme'}; ignoring the event", method)
        return False
    if len(groups) > MAX_GROUPS:
        logger.warning("infooverload: %s: at most %d group types per event; ignoring the event", method, MAX_GROUPS)
        return False
    out = {}
    for gtype, key in groups.items():
        if not isinstance(gtype, str) or not _GROUP_TYPE.fullmatch(gtype):
            logger.warning(
                "infooverload: %s: group type %r must be lowercase letters, digits and _ (at most 32); ignoring the event",
                method,
                gtype,
            )
            return False
        if not isinstance(key, str) or not key or len(key.encode("utf-8")) > _MAX_GROUP_KEY_BYTES:
            logger.warning(
                "infooverload: %s: the %s key must be a non-empty string of at most %d bytes; ignoring the event",
                method,
                gtype,
                _MAX_GROUP_KEY_BYTES,
            )
            return False
        out[gtype] = key
    return out or None


def _normalize_id(v: Any) -> Optional[str]:
    """Returns "" for a missing id, None for an unusable one; ints become strings."""
    if v is None:
        return ""
    if isinstance(v, str):
        return v.strip()
    if isinstance(v, int) and not isinstance(v, bool):
        return str(v)
    return None


def _utc_iso(dt: datetime) -> str:
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=timezone.utc)
    return dt.astimezone(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def _iso_time(ts: Any) -> Optional[str]:
    try:
        if ts is None:
            return _utc_iso(datetime.now(timezone.utc))
        if isinstance(ts, datetime):
            return _utc_iso(ts)
        if isinstance(ts, str):
            s = ts.strip()
            if s[-1:] in ("Z", "z"):
                s = s[:-1] + "+00:00"
            return _utc_iso(datetime.fromisoformat(s))
        if isinstance(ts, (int, float)) and not isinstance(ts, bool):
            return _utc_iso(datetime.fromtimestamp(ts, tz=timezone.utc))
    except (ValueError, OverflowError, OSError):
        return None
    return None


def _json_default(o: Any) -> Any:
    if isinstance(o, datetime):
        return _utc_iso(o)
    if isinstance(o, date):
        return o.isoformat()
    if isinstance(o, Decimal):
        return float(o)
    if isinstance(o, uuid.UUID):
        return str(o)
    if isinstance(o, (set, frozenset)):
        return list(o)
    raise TypeError("%s is not JSON serializable" % type(o).__name__)


def _header(headers: Mapping[str, str], name: str) -> Optional[str]:
    lname = name.lower()
    for k, v in headers.items():
        if k.lower() == lname:
            return v
    return None


def _int(v: Optional[str]) -> int:
    try:
        return max(0, int(v)) if v is not None else 0
    except ValueError:
        return 0


__all__: List[str] = [
    "Client",
    "Response",
    "Timestamp",
    "Transport",
    "urllib_transport",
    "MAX_BATCH_BYTES",
    "MAX_BATCH_EVENTS",
    "MAX_GROUPS",
    "__version__",
]
