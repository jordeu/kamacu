package net.jordeu.kamacu.companion

import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okio.BufferedSink
import java.net.URI
import java.net.URISyntaxException
import java.util.concurrent.TimeUnit

// Requests and their Origin header always have the same authority. The optional
// credential is a reverse proxy token, never the Kamacu MCP instance token.
class Server private constructor(val origin: String, private val token: String, val loopback: Boolean) {
    fun request(path: String): Request.Builder {
        require(path.startsWith("/api/"))
        return Request.Builder().url(origin + path).header("Origin", origin).apply {
            if (token.isNotEmpty()) header("Authorization", "Bearer $token")
        }
    }

    // A proxy can return an error after Kamacu accepted an action. Prevent
    // automatic replays, including a 503 with Retry-After: 0.
    fun post(path: String, json: String): Request.Builder {
        val payload = json.toByteArray()
        return request(path).post(object : RequestBody() {
            override fun contentType() = "application/json".toMediaType()
            override fun contentLength() = payload.size.toLong()
            override fun isOneShot() = true
            override fun writeTo(sink: BufferedSink) { sink.write(payload) }
        })
    }

    companion object {
        // Both assistant startup and an Inbox long poll can wait 30 seconds.
        internal val client = OkHttpClient.Builder()
            .followRedirects(false)
            .followSslRedirects(false)
            .retryOnConnectionFailure(false)
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(50, TimeUnit.SECONDS)
            .callTimeout(55, TimeUnit.SECONDS)
            .build()

        fun parse(address: String, token: String = ""): Server? {
            val text = address.trim()
            val uri = try {
                URI(if ("://" in text) text else "https://$text")
            } catch (_: URISyntaxException) {
                return null
            }
            // Validate before HttpUrl canonicalizes paths such as /../.
            val host = uri.host?.lowercase() ?: return null
            if (uri.rawUserInfo != null || uri.rawQuery != null || uri.rawFragment != null ||
                uri.rawPath !in listOf("", "/") || uri.rawAuthority.endsWith(':') ||
                host.endsWith('.') || uri.port != -1 && uri.port !in 1..65535
            ) return null
            val loopback = host == "127.0.0.1" || host == "localhost"
            val scheme = uri.scheme?.lowercase() ?: return null
            if (scheme != "https" && !(scheme == "http" && loopback)) return null
            if (token.any { it !in '!'..'~' } || token.isNotEmpty() && scheme != "https") return null
            val url = uri.toString().toHttpUrlOrNull() ?: return null
            return Server(url.toString().removeSuffix("/"), token, loopback)
        }
    }
}
