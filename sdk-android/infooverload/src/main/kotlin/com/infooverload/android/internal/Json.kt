package com.infooverload.android.internal

import java.math.BigDecimal
import java.math.BigInteger
import java.util.Date

/**
 * A small JSON encoder and parser, so the SDK needs no dependency (org.json is not usable in JVM unit tests).
 * The encoder only takes values produced by [sanitizeProps]: null, String, Boolean, Long, Double,
 * BigInteger, BigDecimal, Map<String, *> and List<*>.
 */
internal object Json {
    fun stringify(value: Any?): String = StringBuilder().also { write(it, value) }.toString()

    fun write(sb: StringBuilder, value: Any?) {
        when (value) {
            null -> sb.append("null")
            is String -> quote(sb, value)
            is Boolean -> sb.append(if (value) "true" else "false")
            is Long, is Int, is BigInteger, is BigDecimal -> sb.append(value.toString())
            is Double -> sb.append(if (value.isFinite()) value.toString() else "null")
            is Map<*, *> -> {
                sb.append('{')
                var first = true
                for ((k, v) in value) {
                    if (!first) sb.append(',')
                    first = false
                    quote(sb, k.toString())
                    sb.append(':')
                    write(sb, v)
                }
                sb.append('}')
            }
            is List<*> -> {
                sb.append('[')
                value.forEachIndexed { i, v ->
                    if (i > 0) sb.append(',')
                    write(sb, v)
                }
                sb.append(']')
            }
            else -> quote(sb, value.toString())
        }
    }

    fun quote(sb: StringBuilder, s: String) {
        sb.append('"')
        for (c in s) {
            when (c) {
                '"' -> sb.append("\\\"")
                '\\' -> sb.append("\\\\")
                '\n' -> sb.append("\\n")
                '\r' -> sb.append("\\r")
                '\t' -> sb.append("\\t")
                '\b' -> sb.append("\\b")
                '\u000c' -> sb.append("\\f")
                ' ', ' ' -> sb.append("\\u").append(Integer.toHexString(c.code))
                else -> if (c < ' ') {
                    sb.append("\\u00")
                    val hex = Integer.toHexString(c.code)
                    if (hex.length < 2) sb.append('0')
                    sb.append(hex)
                } else {
                    sb.append(c)
                }
            }
        }
        sb.append('"')
    }

    /** Parses JSON. Objects become LinkedHashMap, arrays ArrayList, integers Long, other numbers Double. */
    fun parse(text: String): Any? {
        val p = Parser(text)
        p.skipWs()
        val v = p.value()
        p.skipWs()
        if (p.i != text.length) throw IllegalArgumentException("trailing characters at ${p.i}")
        return v
    }

    /** Parses a JSON object, or returns null for anything else (missing, corrupt, wrong type). */
    @Suppress("UNCHECKED_CAST")
    fun parseObject(text: String?): Map<String, Any?>? {
        if (text.isNullOrEmpty()) return null
        return try {
            parse(text) as? Map<String, Any?>
        } catch (e: Exception) {
            null
        }
    }

    private class Parser(val s: String) {
        var i = 0

        fun skipWs() {
            while (i < s.length && (s[i] == ' ' || s[i] == '\n' || s[i] == '\r' || s[i] == '\t')) i++
        }

        fun value(): Any? {
            if (i >= s.length) fail("unexpected end")
            return when (val c = s[i]) {
                '{' -> obj()
                '[' -> arr()
                '"' -> str()
                't' -> literal("true", true)
                'f' -> literal("false", false)
                'n' -> literal("null", null)
                else -> if (c == '-' || c in '0'..'9') num() else fail("unexpected '$c'")
            }
        }

        private fun obj(): Map<String, Any?> {
            val out = LinkedHashMap<String, Any?>()
            i++
            skipWs()
            if (peek() == '}') {
                i++
                return out
            }
            while (true) {
                skipWs()
                if (peek() != '"') fail("expected key")
                val k = str()
                skipWs()
                expect(':')
                skipWs()
                out[k] = value()
                skipWs()
                when (next()) {
                    ',' -> continue
                    '}' -> return out
                    else -> fail("expected , or }")
                }
            }
        }

        private fun arr(): List<Any?> {
            val out = ArrayList<Any?>()
            i++
            skipWs()
            if (peek() == ']') {
                i++
                return out
            }
            while (true) {
                skipWs()
                out.add(value())
                skipWs()
                when (next()) {
                    ',' -> continue
                    ']' -> return out
                    else -> fail("expected , or ]")
                }
            }
        }

        private fun str(): String {
            i++ // opening quote
            val sb = StringBuilder()
            while (true) {
                if (i >= s.length) fail("unterminated string")
                val c = s[i++]
                when {
                    c == '"' -> return sb.toString()
                    c == '\\' -> {
                        if (i >= s.length) fail("bad escape")
                        when (val e = s[i++]) {
                            '"' -> sb.append('"')
                            '\\' -> sb.append('\\')
                            '/' -> sb.append('/')
                            'b' -> sb.append('\b')
                            'f' -> sb.append('\u000c')
                            'n' -> sb.append('\n')
                            'r' -> sb.append('\r')
                            't' -> sb.append('\t')
                            'u' -> {
                                if (i + 4 > s.length) fail("bad unicode escape")
                                sb.append(s.substring(i, i + 4).toInt(16).toChar())
                                i += 4
                            }
                            else -> fail("bad escape '$e'")
                        }
                    }
                    c < ' ' -> fail("control character in string")
                    else -> sb.append(c)
                }
            }
        }

        private fun num(): Any {
            val start = i
            if (peek() == '-') i++
            while (i < s.length && (s[i] in '0'..'9' || s[i] == '.' || s[i] == 'e' || s[i] == 'E' || s[i] == '+' || s[i] == '-')) i++
            val t = s.substring(start, i)
            if (t.none { it == '.' || it == 'e' || it == 'E' }) t.toLongOrNull()?.let { return it }
            return t.toDoubleOrNull() ?: fail("bad number '$t'")
        }

        private fun literal(word: String, v: Any?): Any? {
            if (!s.startsWith(word, i)) fail("bad literal")
            i += word.length
            return v
        }

        private fun peek(): Char? = if (i < s.length) s[i] else null
        private fun next(): Char? = if (i < s.length) s[i++] else null
        private fun expect(c: Char) {
            if (next() != c) fail("expected '$c'")
        }
        private fun fail(msg: String): Nothing = throw IllegalArgumentException("JSON: $msg at $i")
    }
}

private const val MAX_DEPTH = 16
private val DROP = Any()

/**
 * Copies event properties into JSON-safe values (so the caller may change its map afterwards). Values JSON can't
 * represent (NaN, arbitrary objects, cycles) are dropped and reported through [onDrop] with their path.
 */
internal fun sanitizeProps(props: Map<*, *>?, onDrop: (String) -> Unit): Map<String, Any?> {
    if (props == null || props.isEmpty()) return emptyMap()
    val out = LinkedHashMap<String, Any?>(props.size)
    for ((k, v) in props) {
        if (k == null) {
            onDrop("(null key)")
            continue
        }
        val key = k.toString()
        val clean = sanitizeValue(v, key, 1, onDrop)
        if (clean !== DROP) out[key] = clean
    }
    return out
}

private fun sanitizeValue(v: Any?, path: String, depth: Int, onDrop: (String) -> Unit): Any? {
    if (depth > MAX_DEPTH) {
        onDrop(path)
        return DROP
    }
    return when (v) {
        null, is String, is Boolean, is Long, is BigInteger, is BigDecimal -> v
        is Int -> v.toLong()
        is Short -> v.toLong()
        is Byte -> v.toLong()
        is Double -> if (v.isFinite()) v else drop(path, onDrop)
        // Via the decimal string, so 0.1f is sent as 0.1 and not 0.10000000149011612.
        is Float -> if (v.isFinite()) v.toString().toDouble() else drop(path, onDrop)
        is Number -> v.toDouble().let { if (it.isFinite()) it else drop(path, onDrop) }
        is Char -> v.toString()
        is CharSequence -> v.toString()
        is Enum<*> -> v.name
        is Date -> formatTimestamp(v.time)
        is Map<*, *> -> {
            val out = LinkedHashMap<String, Any?>(v.size)
            for ((k, x) in v) {
                val key = k?.toString() ?: continue
                val clean = sanitizeValue(x, "$path.$key", depth + 1, onDrop)
                if (clean !== DROP) out[key] = clean
            }
            out
        }
        is Iterable<*> -> sanitizeList(v.toList(), path, depth, onDrop)
        is Array<*> -> sanitizeList(v.asList(), path, depth, onDrop)
        is IntArray -> v.map { it.toLong() }
        is LongArray -> v.toList()
        is ShortArray -> v.map { it.toLong() }
        is ByteArray -> v.map { it.toLong() }
        is BooleanArray -> v.toList()
        is DoubleArray -> sanitizeList(v.toList(), path, depth, onDrop)
        is FloatArray -> sanitizeList(v.toList(), path, depth, onDrop)
        is CharArray -> String(v)
        else -> drop(path, onDrop)
    }
}

private fun sanitizeList(list: List<*>, path: String, depth: Int, onDrop: (String) -> Unit): List<Any?> {
    val out = ArrayList<Any?>(list.size)
    list.forEachIndexed { i, x ->
        val clean = sanitizeValue(x, "$path[$i]", depth + 1, onDrop)
        if (clean !== DROP) out.add(clean)
    }
    return out
}

private fun drop(path: String, onDrop: (String) -> Unit): Any {
    onDrop(path)
    return DROP
}
