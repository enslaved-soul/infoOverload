package com.infooverload.android.internal

import java.text.SimpleDateFormat
import java.util.Locale
import java.util.TimeZone

/**
 * RFC 3339 in UTC with milliseconds, e.g. 2026-12-14T10:16:24.123Z (what JavaScript's toISOString gives).
 * Hand-rolled because java.time needs API 26 and SimpleDateFormat is neither thread-safe nor cheap.
 */
internal fun formatTimestamp(ms: Long): String {
    val days = ms.floorDiv(86_400_000L)
    var rem = ms.mod(86_400_000L)
    val hour = rem / 3_600_000L
    rem %= 3_600_000L
    val minute = rem / 60_000L
    rem %= 60_000L
    val second = rem / 1_000L
    val milli = rem % 1_000L

    // Civil date from days since 1970-01-01 (Howard Hinnant's algorithm).
    val z = days + 719_468L
    val era = z.floorDiv(146_097L)
    val doe = z - era * 146_097L
    val yoe = (doe - doe / 1_460L + doe / 36_524L - doe / 146_096L) / 365L
    var year = yoe + era * 400L
    val doy = doe - (365L * yoe + yoe / 4L - yoe / 100L)
    val mp = (5L * doy + 2L) / 153L
    val day = doy - (153L * mp + 2L) / 5L + 1L
    val month = if (mp < 10L) mp + 3L else mp - 9L
    if (month <= 2L) year++

    val sb = StringBuilder(24)
    pad(sb, year, 4).append('-')
    pad(sb, month, 2).append('-')
    pad(sb, day, 2).append('T')
    pad(sb, hour, 2).append(':')
    pad(sb, minute, 2).append(':')
    pad(sb, second, 2).append('.')
    pad(sb, milli, 3).append('Z')
    return sb.toString()
}

private fun pad(sb: StringBuilder, v: Long, width: Int): StringBuilder {
    val s = v.toString()
    for (i in s.length until width) sb.append('0')
    return sb.append(s)
}

/** Retry-After as delay-seconds or an HTTP date, in ms from [nowMs]. Null when absent or unreadable. */
internal fun parseRetryAfter(value: String?, nowMs: Long): Long? {
    val v = value?.trim().orEmpty()
    if (v.isEmpty()) return null
    v.toLongOrNull()?.let { return if (it >= 0) it * 1000L else null }
    return try {
        val fmt = SimpleDateFormat("EEE, dd MMM yyyy HH:mm:ss zzz", Locale.US)
        fmt.timeZone = TimeZone.getTimeZone("GMT")
        val at = fmt.parse(v)?.time ?: return null
        (at - nowMs).coerceAtLeast(0L)
    } catch (e: Exception) {
        null
    }
}
