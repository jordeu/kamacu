package net.jordeu.kamacu.companion

import android.Manifest
import android.app.Notification
import android.app.NotificationManager
import android.os.Build
import android.os.SystemClock
import android.view.View
import android.widget.CheckBox
import android.widget.EditText
import android.widget.RadioGroup
import android.widget.TextView
import androidx.lifecycle.Lifecycle
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.json.JSONObject
import org.junit.After
import org.junit.Assert.*
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import java.net.InetAddress
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

// Same on-device loopback convention as CompanionTest, with a controllable
// pending cursor. No production Inbox or user credentials are involved.
@RunWith(AndroidJUnit4::class)
class InboxDeviceTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val context = instrumentation.targetContext
    private val settings = Settings(context)
    private val notifications = context.getSystemService(NotificationManager::class.java)
    private val server = MockWebServer()
    private val updates = LinkedBlockingQueue<String>()
    private val answers = LinkedBlockingQueue<JSONObject>()
    private val snapshots = AtomicInteger()
    private val longPolls = AtomicInteger()
    @Volatile private var revision = 1
    @Volatile private var queue = listOf("a", "b")
    @Volatile private var failAnswer = false
    @Volatile private var posting = false

    @Before fun setup() {
        settings.inboxAlerts = false
        if (Build.VERSION.SDK_INT >= 33) {
            instrumentation.uiAutomation.grantRuntimePermission(context.packageName, Manifest.permission.POST_NOTIFICATIONS)
        }
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val url = request.requestUrl!!
                val path = url.encodedPath
                if (path == "/api/inbox/pending/changes") {
                    if (url.queryParameter("duration_seconds") == "0") {
                        snapshots.incrementAndGet()
                        return MockResponse().setBody(snapshot(1, queue))
                    }
                    longPolls.incrementAndGet()
                    val update = updates.poll(250, TimeUnit.MILLISECONDS)
                    val since = url.queryParameter("since")
                    return MockResponse().setBody(update ?: """{"changed":false,"next_cursor":$since,"items":[]}""")
                }
                val id = url.pathSegments[2]
                if (id !in queue) return MockResponse().setResponseCode(404)
                val question = JSONObject("""{"id":"$id","revision":$revision,"status":"pending",
                    "summary":"Message $id","question":"Which option?","context":"Full details",
                    "options":[{"id":"x","label":"Option X"}]}""")
                if (request.method == "GET") return MockResponse().setBody(question.toString())
                answers.offer(JSONObject(request.body.readUtf8()))
                if (failAnswer) return MockResponse().setResponseCode(502)
                queue = queue - id
                question.put("status", "answered")
                val reply = MockResponse().setBody("""{"outcome":"accepted","question":$question}""")
                return if (posting) reply.setBodyDelay(1, TimeUnit.SECONDS) else reply
            }
        }
        server.start(InetAddress.getByName("127.0.0.1"), 0)
        settings.save("http://127.0.0.1:${server.port}", "", true, ButtonMapping.OFF)
    }

    private fun snapshot(seq: Int, ids: List<String>) =
        """{"changed":true,"next_cursor":$seq,"items":[${ids.joinToString { """{"id":"$it","summary":"Private"}""" }}]}"""

    private fun notification(id: Int) = notifications.activeNotifications.find { it.id == id }?.notification

    private fun await(what: String, condition: () -> Boolean) {
        val deadline = SystemClock.elapsedRealtime() + 8_000
        while (!condition()) {
            if (SystemClock.elapsedRealtime() > deadline) fail("Timed out waiting for $what")
            Thread.sleep(60)
        }
    }

    private fun ActivityScenario<CatchUpActivity>.waitFor(what: String, test: CatchUpActivity.() -> Boolean) {
        await(what) {
            var done = false
            onActivity { done = it.test() }
            done
        }
    }

    private fun ActivityScenario<CatchUpActivity>.at(id: String) = waitFor("message $id") {
        findViewById<TextView>(R.id.title).text == "Message $id"
    }

    @Test fun visibleNotificationsPauseInBackgroundAndRestartWithAQuietBaseline() {
        ActivityScenario.launch(MainActivity::class.java).use { screen ->
            screen.onActivity {
                it.findViewById<View>(R.id.settings).performClick()
                it.findViewById<CheckBox>(R.id.inboxAlerts).isChecked = true
                it.findViewById<View>(R.id.save).performClick()
            }
            await("initial quiet snapshot") { InboxAlerts.pending.value == 2 }
            assertNull(notification(InboxAlerts.ALERT))
            assertNull(AudioService.calls.value?.sharing)
            updates.offer(snapshot(2, listOf("b", "a")))
            updates.offer(snapshot(3, listOf("b")))
            await("reordered and reduced queue") { InboxAlerts.pending.value == 1 }
            assertNull(notification(InboxAlerts.ALERT))
            updates.offer(snapshot(4, listOf("b", "a")))
            await("alert on return to pending") { notification(InboxAlerts.ALERT) != null }
            val alert = notification(InboxAlerts.ALERT)!!
            assertNotNull(alert.contentIntent)
            assertFalse(alert.extras.getCharSequence(Notification.EXTRA_TEXT).toString().contains("Private"))
            assertTrue(alert.actions.single().actionIntent.isImmutable)
            assertNull(AudioService.calls.value?.sharing)
            screen.moveToState(Lifecycle.State.CREATED)
            await("watch and alert cleared") {
                InboxAlerts.pending.value == null && notification(InboxAlerts.ALERT) == null
            }
            queue = listOf("b", "a", "new-while-away")
            Thread.sleep(400)
            val polls = longPolls.get()
            Thread.sleep(1400)
            assertEquals(polls, longPolls.get())
            screen.moveToState(Lifecycle.State.RESUMED)
            await("fresh baseline on return") { InboxAlerts.pending.value == 3 }
            assertNull(notification(InboxAlerts.ALERT))
            screen.onActivity {
                it.findViewById<View>(R.id.settings).performClick()
                it.findViewById<CheckBox>(R.id.inboxAlerts).isChecked = false
                it.findViewById<View>(R.id.save).performClick()
            }
            await("disabled by user") { !settings.inboxAlerts && InboxAlerts.pending.value == null }
        }
    }

    @Test fun alertCoversAllUnseenArrivalsUntilTheyLeaveTheQueue() {
        settings.inboxAlerts = true
        ActivityScenario.launch(MainActivity::class.java).use {
            await("quiet baseline") { InboxAlerts.pending.value == 2 }
            updates.offer(snapshot(2, queue + "c"))
            await("first alert") { notification(InboxAlerts.ALERT) != null }
            updates.offer(snapshot(3, queue + listOf("c", "d")))
            await("second arrival") { InboxAlerts.pending.value == 4 }
            updates.offer(snapshot(4, queue + "c"))
            await("latest resolved elsewhere") { InboxAlerts.pending.value == 3 }
            // Wait for the next poll so both notification updates have run.
            await("following poll") { longPolls.get() >= 4 }
            assertNotNull(notification(InboxAlerts.ALERT))
            updates.offer(snapshot(5, queue))
            await("both resolved elsewhere") {
                InboxAlerts.pending.value == 2 && notification(InboxAlerts.ALERT) == null
            }
        }
    }

    @Test fun backgroundCallChimesOnlyForNewIdsAndCoalescesRapidArrivals() {
        val frames = AudioFrames { fail("Inbox audio must stay on the phone") }
        settings.inboxAlerts = true
        instrumentation.runOnMainSync { InboxAlerts.call(context, frames) }
        try {
            await("quiet baseline") { InboxAlerts.pending.value == 2 }
            updates.offer(snapshot(2, listOf("b", "a")))
            updates.offer(snapshot(3, listOf("a")))
            await("reordered and reduced queue") { InboxAlerts.pending.value == 1 }
            assertNull(frames.nextPlayback())

            updates.offer(snapshot(4, listOf("a", "c", "d")))
            await("one alert for two messages") { notification(InboxAlerts.ALERT) != null }
            assertTrue(frames.nextPlayback()!!.any { it != 0.toByte() })
            repeat(11) { assertNotNull(frames.nextPlayback()) }
            assertNull(frames.nextPlayback())
            updates.offer(snapshot(5, listOf("a", "c", "d", "e")))
            await("another arrival in the same burst") { InboxAlerts.pending.value == 4 }
            instrumentation.waitForIdleSync()
            assertNull(frames.nextPlayback())
            assertNotNull(notification(InboxAlerts.ALERT))
        } finally {
            instrumentation.runOnMainSync { InboxAlerts.call(context, null) }
            frames.close()
        }
        assertNull(InboxAlerts.pending.value)
    }

    @Test fun skipAndRotationKeepDraftAndPassStableUntilExplicitConfirmation() {
        ActivityScenario.launch(CatchUpActivity::class.java).use { screen ->
            screen.at("a")
            screen.onActivity {
                it.findViewById<RadioGroup>(R.id.choices).getChildAt(1).performClick()
                it.findViewById<EditText>(R.id.answer).setText("Keep this draft")
                it.findViewById<View>(R.id.skip).performClick()
            }
            screen.at("b")
            queue = queue + "c"
            screen.onActivity { it.findViewById<View>(R.id.previous).performClick() }
            screen.at("a")
            screen.recreate()
            screen.at("a")
            posting = true
            screen.onActivity {
                assertEquals("Keep this draft", it.findViewById<EditText>(R.id.answer).text.toString())
                it.findViewById<RadioGroup>(R.id.choices).getChildAt(0).performClick()
                assertTrue(answers.isEmpty())
                it.findViewById<View>(R.id.submit).performClick()
                it.findViewById<View>(R.id.submit).performClick()
            }
            val sent = answers.poll(5, TimeUnit.SECONDS)!!
            assertEquals("x", sent.getString("option_id"))
            assertFalse(sent.has("answer"))
            screen.recreate()
            screen.at("b")
            screen.onActivity { it.findViewById<View>(R.id.skip).performClick() }
            screen.waitFor("end of original pass") { findViewById<View>(R.id.again).isShown }
            assertEquals(1, snapshots.get())
            assertTrue(answers.isEmpty())
            screen.onActivity { it.findViewById<View>(R.id.again).performClick() }
            screen.at("b")
            screen.onActivity { it.findViewById<View>(R.id.skip).performClick() }
            screen.at("c")
        }
    }

    @Test fun newRevisionPausesSubmissionAndAmbiguousDeliveryDoesNotResend() {
        ActivityScenario.launch(CatchUpActivity::class.java).use { screen ->
            screen.at("a")
            revision = 2
            screen.onActivity {
                it.findViewById<RadioGroup>(R.id.choices).getChildAt(1).performClick()
                it.findViewById<EditText>(R.id.answer).setText("My reply")
                it.findViewById<View>(R.id.submit).performClick()
            }
            screen.waitFor("updated question") { findViewById<View>(R.id.reviewed).isShown }
            assertTrue(answers.isEmpty())
            failAnswer = true
            screen.onActivity {
                assertFalse(it.findViewById<View>(R.id.submit).isEnabled)
                it.findViewById<View>(R.id.reviewed).performClick()
                assertEquals("My reply", it.findViewById<EditText>(R.id.answer).text.toString())
                it.findViewById<View>(R.id.submit).performClick()
            }
            screen.waitFor("unknown delivery") { findViewById<View>(R.id.retry).isShown }
            val sent = answers.remove()
            assertEquals(2, sent.getInt("revision"))
            assertEquals("My reply", sent.getString("answer"))
            screen.onActivity {
                assertFalse(it.findViewById<View>(R.id.submit).isEnabled)
                it.findViewById<View>(R.id.retry).performClick()
            }
            screen.at("a")
            screen.onActivity { assertEquals("My reply", it.findViewById<EditText>(R.id.answer).text.toString()) }
            assertTrue(answers.isEmpty())
        }
    }

    @Test fun changingServersDropsTheOldDraftAndDoesNotSendIt() {
        val other = MockWebServer()
        other.start(InetAddress.getByName("127.0.0.1"), 0)
        try {
            other.enqueue(MockResponse().setBody(snapshot(4, listOf("a"))))
            other.enqueue(MockResponse().setBody(
                """{"id":"a","revision":1,"status":"pending","summary":"Another server","question":"Ready?"}"""
            ))
            ActivityScenario.launch(CatchUpActivity::class.java).use { screen ->
                screen.at("a")
                screen.onActivity {
                    it.findViewById<RadioGroup>(R.id.choices).getChildAt(1).performClick()
                    it.findViewById<EditText>(R.id.answer).setText("Old private draft")
                }
                screen.moveToState(Lifecycle.State.CREATED)
                settings.save("http://127.0.0.1:${other.port}", "", true, ButtonMapping.OFF)
                screen.moveToState(Lifecycle.State.RESUMED)
                screen.waitFor("new server") { findViewById<TextView>(R.id.title).text == "Another server" }
                screen.onActivity {
                    assertTrue(it.findViewById<EditText>(R.id.answer).text.isEmpty())
                    assertFalse(it.findViewById<View>(R.id.submit).isEnabled)
                }
                assertEquals(2, other.requestCount)
                assertTrue(answers.isEmpty())
            }
        } finally {
            other.shutdown()
        }
    }

    @After fun close() {
        settings.inboxAlerts = false
        server.shutdown()
    }
}
