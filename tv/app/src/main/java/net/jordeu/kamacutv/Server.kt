package net.jordeu.kamacutv

import java.net.URI
import java.net.URISyntaxException

// Keep the WebView on the configured origin, including its port.
// Never load a URL supplied through an Intent.
class Server private constructor(val origin: String) {
    val usesTailscale: Boolean get() = URI(origin).host.endsWith(".ts.net")

    fun permitsNavigation(url: String): Boolean {
        val uri = parse(url) ?: return false
        if (normalize(uri) != origin) return false
        // Never promote an uploaded document or other API response to the
        // privileged top-level frame. Artifact previews remain sandboxed.
        val path = uri.rawPath ?: return false
        return path != "/api" && !path.startsWith("/api/") &&
            '%' !in path && "//" !in path && ".." !in path && "/./" !in path
    }

    companion object {
        const val SERVICE_TYPE = "_kamacu._tcp"
        private val dnsLabel = Regex("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?")

        // DNS-SD is an untrusted hint. The record carries a bare proxy host,
        // never a navigation URL, a display label or an HTTP fallback.
        fun fromDiscovery(port: Int, attributes: Map<String, ByteArray>): Server? {
            if (port !in 1..65535 || attributes["txtvers"]?.toString(Charsets.US_ASCII) != "1") return null
            val host = attributes["host"]?.toString(Charsets.US_ASCII)?.lowercase() ?: return null
            if (!validDiscoveryHost(host)) return null
            return fromInput("https://$host:$port")
        }

        private fun validDiscoveryHost(host: String): Boolean {
            if (host.length !in 1..250 || host == "localhost" || host.endsWith(".localhost")) return false
            val labels = host.split('.')
            if (!labels.all { it.matches(dnsLabel) }) return false
            if (labels.last().first() in 'a'..'z') return true
            // Avoid shorthand, octal or hex addresses interpreted differently by WebView.
            val first = labels.first().toIntOrNull() ?: return false
            return labels.size == 4 && first in 1..223 && first != 127 && labels.all { label ->
                val octet = label.toIntOrNull() ?: return false
                octet in 0..255 && octet.toString() == label
            }
        }

        fun fromInput(input: String): Server? {
            val text = input.trim()
            val uri = parse(if ("://" in text) text else "https://$text") ?: return null
            if (uri.rawPath !in listOf("", "/") || uri.rawQuery != null || uri.rawFragment != null) return null
            return normalize(uri)?.let { Server(it) }
        }

        private fun parse(value: String): URI? = try {
            URI(value)
        } catch (_: URISyntaxException) {
            null
        }

        private fun normalize(uri: URI): String? {
            val scheme = uri.scheme?.lowercase() ?: return null
            val host = uri.host?.lowercase() ?: return null
            if (scheme != "https" && !(scheme == "http" && host in listOf("localhost", "127.0.0.1"))) return null
            if (uri.rawUserInfo != null || uri.rawAuthority.endsWith(':') || host.endsWith('.')) return null
            val port = uri.port
            if (port != -1 && port !in 1..65535) return null
            val default = if (scheme == "https") 443 else 80
            return "$scheme://$host" + if (port == -1 || port == default) "" else ":$port"
        }
    }
}
