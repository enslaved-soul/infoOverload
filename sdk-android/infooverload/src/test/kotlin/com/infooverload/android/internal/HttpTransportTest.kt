package com.infooverload.android.internal

import com.sun.net.httpserver.HttpServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.net.InetSocketAddress
import java.net.ServerSocket

/** The real HttpURLConnection transport against a local HTTP server (JDK's built-in one). */
class HttpTransportTest {
    private lateinit var server: HttpServer
    private var status = 202
    private var retryAfter: String? = null
    private val requests = ArrayList<Triple<String, Map<String, String>, String>>()

    @Before
    fun start() {
        server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
        server.createContext("/") { ex ->
            val headers = ex.requestHeaders.entries.associate { it.key.lowercase() to it.value.first() }
            requests.add(Triple("${ex.requestMethod} ${ex.requestURI}", headers, ex.requestBody.readBytes().toString(Charsets.UTF_8)))
            retryAfter?.let { ex.responseHeaders.add("Retry-After", it) }
            ex.sendResponseHeaders(status, -1)
            ex.close()
        }
        server.start()
    }

    @After
    fun stop() = server.stop(0)

    private val endpoint get() = "http://127.0.0.1:${server.address.port}/"

    @Test
    fun `posts the batch with the write key header`() {
        val t = HttpTransport(endpoint, "wk_123", Clock { 0 })
        assertEquals(SendResult.Ok, t.send("[{\"event_name\":\"é\"}]"))
        val (line, headers, body) = requests.single()
        assertEquals("POST /v1/batch", line)
        assertEquals("application/json", headers["content-type"])
        assertEquals("wk_123", headers["x-write-key"])
        assertEquals("[{\"event_name\":\"é\"}]", body)
    }

    @Test
    fun `maps statuses and Retry-After`() {
        val t = HttpTransport(endpoint, "wk", Clock { 0 })
        status = 401
        assertEquals(SendResult.Drop(401), t.send("[]"))
        status = 503
        retryAfter = "7"
        assertEquals(SendResult.Retry(7_000), t.send("[]"))
        status = 429
        retryAfter = null
        assertEquals(SendResult.Retry(null), t.send("[]"))
    }

    @Test
    fun `no server means offline, and the probe sees any answer`() {
        val free = ServerSocket(0).use { it.localPort }
        assertEquals(SendResult.Offline, HttpTransport("http://127.0.0.1:$free", "wk", Clock { 0 }).send("[]"))
        assertFalse(HttpProbe("http://127.0.0.1:$free").check())
        status = 503
        assertTrue(HttpProbe(endpoint).check())
        assertEquals("GET /healthz", requests.last().first)
    }
}
