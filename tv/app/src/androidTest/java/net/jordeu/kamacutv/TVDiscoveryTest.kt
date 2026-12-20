package net.jordeu.kamacutv

import android.content.Context
import android.os.SystemClock
import android.view.KeyEvent
import android.view.View
import android.view.ViewGroup
import android.widget.Button
import android.widget.EditText
import android.widget.TextView
import androidx.core.view.children
import androidx.test.core.app.ActivityScenario
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.Assert.*
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class TVDiscoveryTest {
    private val device = InstrumentationRegistry.getInstrumentation()

    private fun withSetup(test: (ActivityScenario<MainActivity>) -> Unit) {
        val context = device.targetContext
        assertTrue(context.packageName.endsWith(".testtv"))
        val prefs = context.getSharedPreferences("tv", Context.MODE_PRIVATE)
        val previous = prefs.getString("origin", null)
        prefs.edit().remove("origin").commit()
        try {
            ActivityScenario.launch(MainActivity::class.java).use { test(it) }
            assertFalse("merely selecting a server saved its address", prefs.contains("origin"))
        } finally {
            prefs.edit().putString("origin", previous).commit()
        }
    }

    @Test fun cancelPreservesManualInputAndReleasesSearch() = withSetup { scenario ->
        scenario.onActivity { activity ->
            val search = activity.findViewById<Button>(R.id.find_servers)
            assertTrue(search.isFocused)
            activity.findViewById<EditText>(R.id.server).setText("https://my.example.test")
        }
        device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
        device.waitForIdleSync()
        scenario.onActivity { assertTrue(it.findViewById<View>(R.id.search_panel).isShown) }
        device.sendKeyDownUpSync(KeyEvent.KEYCODE_BACK)
        device.waitForIdleSync()
        scenario.onActivity { activity ->
            assertFalse(activity.findViewById<View>(R.id.search_panel).isShown)
            assertEquals("https://my.example.test", activity.findViewById<EditText>(R.id.server).text.toString())
            assertEquals(activity.getString(R.string.find_servers), activity.findViewById<Button>(R.id.find_servers).text)
        }
    }

    @Test fun searchTimesOutAndCanBeRetried() = withSetup { scenario ->
        device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
        val deadline = SystemClock.elapsedRealtime() + 14_000
        var searching = true
        while (searching && SystemClock.elapsedRealtime() < deadline) {
            scenario.onActivity { searching = it.findViewById<View>(R.id.search_progress).isShown }
            if (searching) SystemClock.sleep(150)
        }
        scenario.onActivity { activity ->
            val search = activity.findViewById<Button>(R.id.find_servers)
            assertTrue(search.isFocused)
            assertEquals(activity.getString(R.string.retry_search), search.text)
            val rows = activity.findViewById<ViewGroup>(R.id.search_results)
            val expected = if (rows.childCount == 0) R.string.search_empty else R.string.choose_server
            assertEquals(activity.getString(expected), activity.findViewById<TextView>(R.id.search_status).text)
        }
        device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
        device.waitForIdleSync()
        scenario.onActivity { assertTrue(it.findViewById<View>(R.id.search_progress).isShown) }
        device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
        device.waitForIdleSync()
        scenario.onActivity { assertFalse(it.findViewById<View>(R.id.search_panel).isShown) }
    }

    @Test fun selectAdvertisementWithRemote() {
        assumeTrue(InstrumentationRegistry.getArguments().getString("discovery") == "true")
        val origin = "https://kamacu-discovery.example.test:8443"
        withSetup { scenario ->
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
            val deadline = SystemClock.elapsedRealtime() + 14_000
            var index = -1
            while (index < 0 && SystemClock.elapsedRealtime() < deadline) {
                scenario.onActivity { activity ->
                    val rows = activity.findViewById<ViewGroup>(R.id.search_results).children.toList()
                    index = rows.indexOfFirst { (it as Button).text == origin }
                    assertTrue(rows.count { it.tag == origin } <= 1)
                }
                if (index < 0) SystemClock.sleep(100)
            }
            scenario.onActivity { activity ->
                assertTrue(activity.findViewById<TextView>(R.id.search_status).text.toString(), index >= 0)
                assertEquals("", activity.findViewById<EditText>(R.id.server).text.toString())
            }
            repeat(index + 1) { device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_DOWN) }
            device.waitForIdleSync()
            scenario.onActivity { assertEquals(origin, it.currentFocus?.tag) }
            device.sendKeyDownUpSync(KeyEvent.KEYCODE_DPAD_CENTER)
            device.waitForIdleSync()
            scenario.onActivity { activity ->
                assertEquals(origin, activity.findViewById<EditText>(R.id.server).text.toString())
                assertTrue(activity.findViewById<Button>(R.id.connect).isFocused)
                assertFalse(activity.findViewById<View>(R.id.search_panel).isShown)
            }
        }
    }
}
