package net.jordeu.kamacu.companion

import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.yield
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.json.JSONException
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Test
import java.util.concurrent.TimeUnit

class InboxApiTest {
    private val backend = MockWebServer()
    private val origin get() = backend.url("/").toString().removeSuffix("/")
    private val api by lazy { InboxApi(Server.parse(origin)!!) }
    private val item = """{"id":"q","status":"pending","revision":7,"question":"Which area?",
        "options":[{"id":"near","label":"Within 5 km","recommended":true}]}"""

    @After fun close() = backend.shutdown()

    private fun enqueue(body: String) = backend.enqueue(MockResponse().setBody(body))
    private fun message(json: JSONObject = JSONObject(item)) = InboxMessage.parse(json, "q")
    private fun result(outcome: String, status: String, revision: Int = 7) =
        """{"outcome":"$outcome","question":{"status":"$status","revision":$revision,"id":"q"}}"""

    private fun request(method: String, path: String, auth: String? = null) =
        backend.takeRequest(3, TimeUnit.SECONDS)!!.also {
            assertEquals(method, it.method)
            assertEquals(path, it.path)
            assertEquals(origin, it.getHeader("Origin"))
            assertEquals(auth, it.getHeader("Authorization"))
        }

    @Test fun firstSnapshotIsQuietAndChangesIdentifyNewlyVisibleIdsOnly() {
        val tracker = InboxTracker()
        assertTrue(tracker.update(PendingPage(5, setOf("a", "b"))).isEmpty())
        assertTrue(tracker.update(PendingPage(5, null)).isEmpty()) // timeout
        assertTrue(tracker.update(PendingPage(6, setOf("b", "a"))).isEmpty()) // edit or requeue
        assertEquals(setOf("c", "d"), tracker.update(PendingPage(8, setOf("b", "c", "d"))))
        assertTrue(tracker.update(PendingPage(9, emptySet())).isEmpty())
        assertEquals(setOf("b"), tracker.update(PendingPage(10, setOf("b"))))
    }

    @Test fun emptyDatabaseAndLongPollTimeoutHaveDifferentMeanings() = runBlocking {
        enqueue("""{"changed":false,"next_cursor":0,"items":[]}""")
        assertEquals(PendingPage(0, emptySet()), api.pending())
        request("GET", "/api/inbox/pending/changes?snapshot=1&since=0&duration_seconds=0")
        enqueue("""{"changed":false,"next_cursor":0,"items":[]}""")
        assertEquals(PendingPage(0, null), api.pending(0))
        request("GET", "/api/inbox/pending/changes?snapshot=1&since=0&duration_seconds=30")
        val ids = (60 downTo 1).map { "q-$it" }
        enqueue("""{"changed":true,"next_cursor":78,"items":[${ids.joinToString { """{"id":"$it"}""" }}]}""")
        assertEquals(ids, api.pending(0).ids!!.toList())
    }

    @Test fun tlsOriginAndProxyCredentialApplyToChangesReadingAndReplies() = runBlocking {
        val cert = HeldCertificate.Builder().addSubjectAlternativeName("localhost")
            .addSubjectAlternativeName("127.0.0.1").build()
        backend.useHttps(HandshakeCertificates.Builder().heldCertificate(cert).build().sslSocketFactory(), false)
        val trusted = HandshakeCertificates.Builder().addTrustedCertificate(cert.certificate).build()
        val client = Server.client.newBuilder().sslSocketFactory(trusted.sslSocketFactory(), trusted.trustManager).build()
        val secured = InboxApi(Server.parse(origin, "private")!!, client)
        enqueue("""{"changed":true,"next_cursor":9,"items":[{"id":"q"}]}""")
        enqueue(item)
        enqueue(result("accepted", "answered"))
        val msg = secured.message(secured.pending(7).ids!!.single())
        assertTrue(secured.respond(msg, InboxResponse.Choice("near")))
        request("GET", "/api/inbox/pending/changes?snapshot=1&since=7&duration_seconds=30", "Bearer private")
        request("GET", "/api/inbox/q?pending=1", "Bearer private")
        val body = JSONObject(request("POST", "/api/inbox/q/answer", "Bearer private").body.readUtf8())
        assertEquals(7, body.getInt("revision"))
        assertEquals("near", body.getString("option_id"))
        assertFalse(body.has("answer"))
    }

    @Test fun customAndDismissEachSendOnlyTheirOwnFields() = runBlocking {
        enqueue(result("accepted", "answered"))
        assertTrue(api.respond(message(), InboxResponse.Custom("  Try both  ")))
        val reply = JSONObject(request("POST", "/api/inbox/q/answer").body.readUtf8())
        assertEquals(setOf("revision", "answer"), reply.keys().asSequence().toSet())
        assertEquals("Try both", reply.getString("answer"))
        enqueue(result("dismissed", "dismissed"))
        assertTrue(api.respond(message(), InboxResponse.Dismiss))
        val dismiss = JSONObject(request("POST", "/api/inbox/q/dismiss").body.readUtf8())
        assertEquals(setOf("revision"), dismiss.keys().asSequence().toSet())
        assertEquals(7, dismiss.getInt("revision"))
    }

    @Test fun staleOrUnconfirmedActionsDoNotAdvanceOrRetry() = runBlocking {
        for (res in listOf(
            result("stale_revision", "pending", 8), result("already_resolved", "answered"),
            result("already_snoozed", "pending"), result("accepted", "answered", 8),
        )) {
            enqueue(res)
            assertFalse(api.respond(message(), InboxResponse.Choice("near")))
        }
        backend.enqueue(MockResponse().setResponseCode(503).addHeader("Retry-After", "0"))
        enqueue(result("accepted", "answered"))
        val error = runCatching { api.respond(message(), InboxResponse.Choice("near")) }.exceptionOrNull()
        assertEquals(503, (error as InboxHttpError).code)
        assertEquals(5, backend.requestCount)
    }

    @Test fun cancellingAnInboxWatchReleasesItsLongPoll() = runBlocking {
        backend.enqueue(MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE))
        val poll = async { api.pending(7) }
        yield()
        request("GET", "/api/inbox/pending/changes?snapshot=1&since=7&duration_seconds=30")
        poll.cancelAndJoin()
        assertTrue(poll.isCancelled)
    }

    @Test fun invalidIdsCannotChangeTheDestinationOrEmptyTheQueue() = runBlocking {
        for (id in listOf("../audio", "..", "q?x", "q/answer", "", "%2E%2E")) {
            assertTrue(runCatching { api.message(id) }.exceptionOrNull() is JSONException)
        }
        assertEquals(0, backend.requestCount)
        enqueue("""{"changed":true,"next_cursor":7,"items":[{"id":null}]}""")
        assertTrue(runCatching { api.pending(4) }.exceptionOrNull() is JSONException)
        enqueue("""{"changed":false,"next_cursor":5,"items":[]}""")
        assertTrue(runCatching { api.pending(8) }.exceptionOrNull() is JSONException)
    }

    @Test fun terminalAndUncertainMessagesNeverOfferUnsafeReplies() {
        val terminal = message(JSONObject(item).put("delivery_mode", "terminal"))
        assertFalse(terminal.canWrite)
        assertTrue(terminal.choices.isEmpty())
        val claude = message(JSONObject(item).put("delivery_mode", "claude_question"))
        assertFalse(claude.canWrite)
        assertTrue(claude.choices.single().recommended)
        assertThrows(IllegalArgumentException::class.java) { InboxResponse.Custom("hi").payload(claude) }
        val uncertain = message(JSONObject(item).put("answer_source", "inbox_agent").put("delivery_status", "uncertain"))
        assertTrue(uncertain.uncertain)
        assertFalse(uncertain.canWrite)
        assertTrue(uncertain.choices.isEmpty())
        assertThrows(IllegalArgumentException::class.java) { InboxResponse.Choice("near").payload(uncertain) }
    }

    @Test fun hiddenArchivedAndSnoozedQuestionsAreUnavailable() {
        for (msg in listOf(
            JSONObject(item).put("hidden", true), JSONObject(item).put("status", "dismissed"),
            JSONObject(item).put("snoozed_until", 1234567L),
        )) {
            assertEquals(404, assertThrows(InboxHttpError::class.java) { message(msg) }.code)
        }
        assertThrows(JSONException::class.java) { message(JSONObject(item).put("id", "other")) }
        assertThrows(JSONException::class.java) { message(JSONObject(item).put("revision", 0)) }
    }

    @Test fun draftRequiresCurrentVersionAndAnExplicitOptionOrValidCustomText() {
        val msg = message()
        val draft = CatchUpModel.Draft(msg.revision, false)
        assertNull(draft.reply(msg))
        draft.text = "draft"
        draft.option = "near"
        assertEquals(InboxResponse.Choice("near"), draft.reply(msg))
        assertNull(draft.reply(msg.copy(revision = 8)))
        draft.custom = true
        assertEquals(InboxResponse.Custom("draft"), draft.reply(msg))
        draft.text = "é".repeat(8001)
        assertNull(draft.reply(msg))
        draft.text = "   "
        assertNull(draft.reply(msg))
    }

    @Test fun completionOnlyOffersServerSuppliedCloseAndLegalMoveChoices() {
        val raw = JSONObject(item).put("kind", "completion").put("task_id", 5)
        val options = raw.getJSONArray("options")
        options.put(JSONObject("""{"id":"exit","label":"Close session"}"""))
        options.put(JSONObject("""{"id":"move_to_done","label":"Move to done and close session"}"""))
        assertEquals(listOf("exit", "move_to_done"), message(raw).choices.map { it.id })
        assertEquals("exit", message(raw.put("task_id", 0)).choices.single().id)
        assertTrue(message(raw).canWrite)
    }
}
