package net.jordeu.kamacu.companion

import org.junit.Assert.*
import org.junit.Test

class ServerTest {
    @Test fun canonicalOriginAndProxyAuthorizationMatchForBothProtocols() {
        val token = "test-key.dummy"
        val server = Server.parse("  My.Kamacu.test:8443/  ", token)!!
        assertEquals("https://my.kamacu.test:8443", server.origin)
        for (path in listOf("/api/audio", "/api/audio/ws", "/api/sessions?scope=assistant")) {
            val request = server.request(path).build()
            assertEquals(server.origin, request.header("Origin"))
            assertEquals(server.origin + path, request.url.toString())
            assertEquals("Bearer $token", request.header("Authorization"))
        }
        assertFalse(server.toString().contains(token))
        assertEquals("https://kamacu.test", Server.parse("https://kamacu.test:443/")?.origin)
    }

    @Test fun onlyExactLoopbackAllowsHttpAndNeverWithCredentials() {
        for (host in listOf("127.0.0.1", "localhost")) {
            val origin = "http://$host:7333"
            assertEquals(origin, Server.parse(origin)?.origin)
            assertNull(Server.parse(origin)!!.request("/api/audio").build().header("Authorization"))
            assertNull(Server.parse(origin, "secret"))
        }
    }

    @Test fun refusesAmbiguousOriginsAndHeaderInjection() {
        for (input in listOf(
            "", "http://192.168.1.1:7333", "http://localhost.example", "http://127.0.0.1.example",
            "http://127.1", "https://user:pass@kamacu.test", "https://kamacu.test@evil.example",
            "https://kamacu.test/../", "kamacu.test/path", "kamacu.test?", "kamacu.test#",
            "https://kamacu.test:", "https://kamacu.test:65536", "https://kamacu.test:0",
            "https://kamacu.test\\@evil", "ws://localhost", "https:///server", "file:///etc/hosts",
        )) assertNull(input, Server.parse(input))
        assertNull(Server.parse("kamacu.test", "secret\r\nX-Header: forged"))
        assertNull(Server.parse("kamacu.test", "Bearer value"))
    }
}
