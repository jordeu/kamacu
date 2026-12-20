package net.jordeu.kamacutv

import org.junit.Assert.*
import org.junit.Test

class ServerTest {
    private fun discovery(host: String, port: Int = 443, version: String = "1") =
        Server.fromDiscovery(port, mapOf("txtvers" to version.toByteArray(), "host" to host.toByteArray()))

    @Test fun buildsOnlyAnHttpsOriginFromDiscovery() {
        assertEquals("https://tv.example", discovery("TV.EXAMPLE")?.origin)
        assertEquals("https://tv.example:7443", discovery("tv.example", 7443)?.origin)
        assertEquals("https://192.168.10.2", discovery("192.168.10.2")?.origin)
        assertEquals("https://127.tv.example", discovery("127.tv.example")?.origin)
        assertTrue(discovery("my-host.tailnet.ts.net")!!.usesTailscale)
        assertFalse(discovery("my-host.ts.net.example")!!.usesTailscale)
        assertNull(Server.fromDiscovery(443, emptyMap()))
        assertNull(Server.fromDiscovery(443, mapOf("txtvers" to byteArrayOf(49))))
        assertNull(discovery("tv.example", version = "2"))
        for (port in listOf(-1, 0, 65536)) assertNull(discovery("tv.example", port))
    }

    @Test fun rejectsUntrustedDiscoveryFields() {
        for (host in listOf("", "127.0.0.1", "localhost", "test.localhost", "0.0.0.0", "tv..example",
            "127.1", "2130706433", "0x7f000001", "0177.0.0.1", "224.0.0.251", "192.168.10.256",
            "192.168.01.1", "-test.example", "tv-.example", "a".repeat(64) + ".example",
            "https://tv.example", "user@tv.example", "tv.example:8443", "tv.example/global", "tv.example?secret",
            "tv.example#tab", "tv.example%2Fapi", "tv.example.", "tv.example\u0000", "tv.example\nother",
            "tv.\u202etest", "tv.exämple", " tv.example", "a".repeat(251))) {
            assertNull(host, discovery(host))
        }
    }

    @Test fun normalizesPrivateServerAddresses() {
        assertEquals("https://tv.example", Server.fromInput(" TV.EXAMPLE:443/ ")?.origin)
        assertEquals("https://tv.example:7443", Server.fromInput("https://tv.example:7443")?.origin)
        assertEquals("http://127.0.0.1:7333", Server.fromInput("http://127.0.0.1:7333/")?.origin)
        assertEquals("http://localhost", Server.fromInput("http://localhost:80")?.origin)
    }

    @Test fun rejectsUnsafeAddresses() {
        for (input in listOf("", "http://tv.lan", "file:///test", "https://example.test/a",
            "https://user:pass@example.org", "https://example.org?token=a", "https://example.org#top",
            "http://localhost.evil.net", "https://example.org:65536", "javascript:alert(1)", "https://example.org:0",
            "http://127.0.0.1@other.net", "https://example.org\\@other.net", "https://example.org:")) {
            assertNull(input, Server.fromInput(input))
        }
    }

    @Test fun pinsMainFrameIncludingPort() {
        val server = Server.fromInput("https://tv.example:8443")!!
        assertTrue(server.permitsNavigation("https://tv.example:8443/global?tab=agent"))
        for (url in listOf("https://tv.example", "https://tv.example.evil:8443", "http://tv.example:8443",
            "javascript:alert(1)", "//tv.example:8443/", "https://tv.example:8443@evil",
            "https://tv.example:8443/api/artifact-content/a/b/index.html",
            "https://tv.example:8443//api/data", "https://tv.example:8443/./api/data",
            "https://tv.example:8443/projects/../api/data", "https://tv.example:8443/api%2fdata",
            "https://tv.example:8443/%61pi/artifact-content/a/b/index.html")) {
            assertFalse(url, server.permitsNavigation(url))
        }
    }
}
