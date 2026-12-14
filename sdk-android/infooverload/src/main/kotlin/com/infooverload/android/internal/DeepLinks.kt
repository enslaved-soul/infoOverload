package com.infooverload.android.internal

import java.io.ByteArrayOutputStream
import java.nio.ByteBuffer
import java.nio.charset.CharacterCodingException
import java.nio.charset.CodingErrorAction

/** Port of sdk-react-native/src/deeplink.ts. */

internal val UTM_KEYS = listOf("utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content")

/** Kept as initial_* for the device's first session: enough to attribute an install without copying every tag. */
private val FIRST_TOUCH_KEYS = listOf("utm_source", "utm_medium", "utm_campaign")

private val CREDENTIALS = Regex("^([a-z][a-z0-9+.-]*://)[^/?#]*@", RegexOption.IGNORE_CASE)

internal data class DeepLink(
    /** The link without its query string, fragment or credentials, e.g. myapp://product/42. */
    val link: String,
    /** utm_* tags, plus any parameters the app chose to keep (deepLinkParams). */
    val params: Map<String, String>,
)

/**
 * Reads a deep link (custom scheme or app link). Only utm_* and the [keep] parameters are read: links often
 * carry tokens (sign-in, password reset) that must not end up in analytics, so the rest of the query is dropped.
 */
internal fun parseDeepLink(raw: String?, keep: List<String> = emptyList()): DeepLink? {
    val s = raw?.trim().orEmpty()
    if (s.isEmpty()) return null
    val hash = s.indexOf('#')
    val noHash = if (hash >= 0) s.substring(0, hash) else s
    val q = noHash.indexOf('?')
    val base = (if (q >= 0) noHash.substring(0, q) else noHash).replaceFirst(CREDENTIALS, "$1")
    val params = LinkedHashMap<String, String>()
    if (q >= 0) {
        for (part in noHash.substring(q + 1).split('&')) {
            val eq = part.indexOf('=')
            if (eq <= 0) continue
            val key = decodeComponent(part.substring(0, eq)).trim()
            val value = decodeComponent(part.substring(eq + 1)).trim()
            val wanted = key in UTM_KEYS || key in keep
            if (wanted && value.isNotEmpty() && key !in params) params[key] = value.take(200)
        }
    }
    return DeepLink(base.take(500), params)
}

/** The utm_* tags of a link: what makes it a traffic source. */
internal fun utmOf(params: Map<String, String>): Map<String, Any?> {
    val out = LinkedHashMap<String, Any?>()
    for (k in UTM_KEYS) params[k]?.takeIf { it.isNotEmpty() }?.let { out[k] = it }
    return out
}

/** The first-touch properties (initial_*) for a session's source. */
internal fun firstTouch(touch: Map<String, Any?>): Map<String, Any?> {
    val out = LinkedHashMap<String, Any?>()
    for (k in FIRST_TOUCH_KEYS) {
        val v = touch[k]
        if (v is String && v.isNotEmpty()) out["initial_$k"] = v
    }
    return out
}

/**
 * decodeURIComponent(s.replace(/\+/g, " ")), returning [s] unchanged when it isn't valid percent-encoded UTF-8,
 * like the TypeScript version does when decodeURIComponent throws.
 */
internal fun decodeComponent(s: String): String {
    if (s.indexOf('%') < 0 && s.indexOf('+') < 0) return s
    val plus = s.replace('+', ' ')
    val out = ByteArrayOutputStream(plus.length)
    var i = 0
    while (i < plus.length) {
        val c = plus[i]
        if (c == '%') {
            if (i + 2 >= plus.length) return s
            val hi = Character.digit(plus[i + 1], 16)
            val lo = Character.digit(plus[i + 2], 16)
            if (hi < 0 || lo < 0) return s
            out.write(hi * 16 + lo)
            i += 3
        } else {
            val n = if (Character.isHighSurrogate(c) && i + 1 < plus.length) 2 else 1
            out.write(plus.substring(i, i + n).toByteArray(Charsets.UTF_8))
            i += n
        }
    }
    return try {
        Charsets.UTF_8.newDecoder()
            .onMalformedInput(CodingErrorAction.REPORT)
            .onUnmappableCharacter(CodingErrorAction.REPORT)
            .decode(ByteBuffer.wrap(out.toByteArray()))
            .toString()
    } catch (e: CharacterCodingException) {
        s
    }
}
