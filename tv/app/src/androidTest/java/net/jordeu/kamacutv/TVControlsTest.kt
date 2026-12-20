package net.jordeu.kamacutv

import android.content.Context
import android.os.SystemClock
import android.view.KeyEvent
import android.view.ViewConfiguration
import android.view.ViewGroup
import android.webkit.WebView
import android.widget.EditText
import androidx.core.view.children
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import java.net.InetAddress
import java.net.ServerSocket
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import kotlin.concurrent.thread
import org.junit.Assert.*
import org.junit.Test
import org.junit.runner.RunWith

// The WebView connects only to a disposable page on the device.
@RunWith(AndroidJUnit4::class)
class TVControlsTest {
    private val device = InstrumentationRegistry.getInstrumentation()

    @Test fun connectSelectHoldAndReopen() {
        val html = """
            <!doctype html><html data-kamacu-tv><button id="pick" onclick="selections++">Pick</button>
            <script>
              let selections = 0, backs = 0, pages = [];
              window.KamacuTV = {
                menu() { pick.focus() }, back() { backs++; return true }, scroll(direction) { pages.push(direction) }
              };
            </script></html>
        """.trimIndent()
        withPage(html) { scenario ->
            waitForPage(scenario, "navigator.userAgent.includes(' KamacuTV/1') && document.activeElement === pick")
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
            waitForPage(scenario, "selections === 1")
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_PAGE_DOWN)
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_PAGE_UP)
            waitForPage(scenario, "pages.join(',') === 'down,up'")
            val now = SystemClock.uptimeMillis()
            device.sendKeySync(KeyEvent(now, now, KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_DPAD_CENTER, 0))
            SystemClock.sleep(ViewConfiguration.getLongPressTimeout().toLong() + 350)
            device.sendKeySync(KeyEvent(now, SystemClock.uptimeMillis(), KeyEvent.ACTION_UP, KeyEvent.KEYCODE_DPAD_CENTER, 0))
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_DOWN)
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
            waitForPointer(scenario, true)
            scenario.onActivity { activity ->
                // Some launchers intercept Channel keys before the app sees them.
                val root = frame(activity)
                for (key in listOf(KeyEvent.KEYCODE_CHANNEL_UP, KeyEvent.KEYCODE_CHANNEL_DOWN)) {
                    root.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, key))
                    root.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_UP, key))
                }
                val cursor = root.children.filterIsInstance<Pointer>().single()
                for (step in 1..root.height) {
                    if (!cursor.move(KeyEvent.KEYCODE_DPAD_DOWN, 10)) break
                }
            }
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_DOWN)
            waitForPage(scenario, "pages.join(',') === 'down,up,up,down,down'")
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_BACK)
            waitForPointer(scenario, false)
            waitForPage(scenario, "selections === 1")
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_BACK)
            waitForPage(scenario, "backs === 1")
            scenario.recreate()
            waitForPage(scenario, "document.activeElement === pick && selections === 0")
        }
    }

    @Test fun namedBrowserBeforeTVLayout() {
        val html = """
            <!doctype html><title>Kamacu</title><div id="root">
              <button id="pick" data-slot="sidebar-trigger">Toggle sidebar</button>
              <button id="extra" data-slot="audio-controls">Other device</button>
            </div>
            <script>
              const key = "kamacu.frontend";
              if (!localStorage.getItem(key)) {
                localStorage.setItem(key, JSON.stringify({name:"Browser 23AF", mode:"navigate"}));
              }
              let profile = JSON.parse(localStorage.getItem(key));
              addEventListener("storage", () => { profile = JSON.parse(localStorage.getItem(key)); });
            </script>
        """.trimIndent()
        withPage(html) { scenario ->
            waitForPage(scenario, "profile.name === 'Kamacu TV' && profile.mode === 'navigate' && !extra.offsetWidth")
            waitForPage(scenario, "(localStorage.setItem(key, JSON.stringify({name:'Office',mode:'off'})), true)")
            scenario.recreate()
            waitForPage(scenario, "profile.name === 'Office' && profile.mode === 'off' && document.activeElement === pick")
        }
    }

    private fun withPage(html: String, test: (ActivityScenario<MainActivity>) -> Unit) {
        val context = device.targetContext
        assertTrue(context.packageName.endsWith(".testtv"))
        val prefs = context.getSharedPreferences("tv", Context.MODE_PRIVATE)
        val previous = prefs.getString("origin", null)
        prefs.edit().remove("origin").commit()
        try {
            ServerSocket(0, 4, InetAddress.getByName("127.0.0.1")).use { server ->
                val origin = "http://127.0.0.1:${server.localPort}"
                servePage(server, html)
                ActivityScenario.launch(MainActivity::class.java).use { scenario ->
                    scenario.onActivity { activity ->
                        val address = activity.findViewById<EditText>(R.id.server)
                        address.setText(origin)
                        activity.findViewById<android.view.View>(R.id.connect).performClick()
                    }
                    test(scenario)
                    assertEquals(origin, prefs.getString("origin", null))
                }
            }
        } finally {
            prefs.edit().putString("origin", previous).commit()
        }
    }

    private fun frame(activity: MainActivity) =
        activity.findViewById<ViewGroup>(android.R.id.content).getChildAt(0) as ViewGroup

    // Android dispatches Back through the system after key-up, sometimes
    // after the next idle callback on the app's UI thread.
    private fun waitForPointer(scenario: ActivityScenario<MainActivity>, visible: Boolean) {
        val deadline = SystemClock.uptimeMillis() + 3000
        while (SystemClock.uptimeMillis() < deadline) {
            var found = false
            scenario.onActivity { found = frame(it).children.any { child -> child is Pointer } }
            if (found == visible) return
            SystemClock.sleep(40)
        }
        fail("Expected pointer visibility to become $visible")
    }

    private fun waitForPage(scenario: ActivityScenario<MainActivity>, condition: String) {
        val deadline = SystemClock.uptimeMillis() + 10000
        while (SystemClock.uptimeMillis() < deadline) {
            val result = LinkedBlockingQueue<String>()
            scenario.onActivity { activity ->
                val view = frame(activity).getChildAt(0) as? WebView
                view?.evaluateJavascript(condition) { result.offer(it) }
            }
            if (result.poll(300, TimeUnit.MILLISECONDS) == "true") return
            SystemClock.sleep(60)
        }
        fail("Page did not satisfy $condition")
    }

    private fun servePage(server: ServerSocket, html: String) = thread(isDaemon = true) {
        while (!server.isClosed) {
            val socket = try { server.accept() } catch (_: java.net.SocketException) { return@thread }
            socket.use {
                it.soTimeout = 2000
                try {
                    val headers = it.getInputStream().bufferedReader()
                    while (!headers.readLine().isNullOrEmpty()) { /* drain headers */ }
                    val response = "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nConnection: close\r\n\r\n$html"
                    it.getOutputStream().write(response.toByteArray())
                } catch (_: java.io.IOException) { /* renderer closed a speculative connection */ }
            }
        }
    }
}
