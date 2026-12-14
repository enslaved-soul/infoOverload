package com.infooverload.android.internal

import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

internal fun baseUrl(endpoint: String): String = endpoint.trim().trimEnd('/')

/** Maps an HTTP status to what the queue should do, as sdk-core does. */
internal fun resultFor(status: Int, retryAfter: String?, nowMs: Long): SendResult = when {
    status in 200..299 -> SendResult.Ok
    status == 429 || status >= 500 -> SendResult.Retry(parseRetryAfter(retryAfter, nowMs))
    else -> SendResult.Drop(status)
}

/** POST {endpoint}/v1/batch with HttpURLConnection. Runs on the SDK's network thread. */
internal class HttpTransport(
    endpoint: String,
    private val writeKey: String,
    private val clock: Clock,
    private val timeoutMs: Int = 15_000,
) : Transport {
    private val url = URL("${baseUrl(endpoint)}/v1/batch")

    override fun send(body: String): SendResult {
        val bytes = body.toByteArray(Charsets.UTF_8)
        var conn: HttpURLConnection? = null
        return try {
            conn = url.openConnection() as HttpURLConnection
            conn.requestMethod = "POST"
            conn.connectTimeout = timeoutMs
            conn.readTimeout = timeoutMs
            conn.doOutput = true
            conn.useCaches = false
            conn.setFixedLengthStreamingMode(bytes.size)
            conn.setRequestProperty("Content-Type", "application/json")
            conn.setRequestProperty("X-Write-Key", writeKey)
            conn.outputStream.use { it.write(bytes) }
            val status = conn.responseCode
            val retryAfter = conn.getHeaderField("Retry-After")
            drain(if (status >= 400) conn.errorStream else conn.inputStream)
            resultFor(status, retryAfter, clock.nowMs())
        } catch (e: IOException) {
            SendResult.Offline // no HTTP response at all: no network, DNS, connection refused, timeout
        } finally {
            conn?.disconnect()
        }
    }
}

/** GET {endpoint}/healthz. Any HTTP response means the network and server are reachable; only silence is offline. */
internal class HttpProbe(endpoint: String, private val timeoutMs: Int = 5_000) : Probe {
    private val url = URL("${baseUrl(endpoint)}/healthz")

    override fun check(): Boolean {
        var conn: HttpURLConnection? = null
        return try {
            conn = url.openConnection() as HttpURLConnection
            conn.connectTimeout = timeoutMs
            conn.readTimeout = timeoutMs
            conn.useCaches = false
            val status = conn.responseCode
            drain(if (status >= 400) conn.errorStream else conn.inputStream)
            true
        } catch (e: IOException) {
            false
        } finally {
            conn?.disconnect()
        }
    }
}

private fun drain(stream: InputStream?) {
    try {
        stream?.use { s ->
            val buf = ByteArray(1024)
            while (s.read(buf) != -1) Unit
        }
    } catch (e: IOException) {
        // the status is all we need
    }
}
