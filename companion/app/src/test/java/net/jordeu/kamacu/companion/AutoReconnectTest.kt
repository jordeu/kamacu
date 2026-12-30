package net.jordeu.kamacu.companion

import org.junit.Assert.*
import org.junit.Test

class AutoReconnectTest {
    private val retry = AutoReconnect()

    private fun drop(now: Long, failure: Failure = Failure.NETWORK) = retry.lost(now, failure, live = true)
    private fun attemptFails(now: Long, failure: Failure = Failure.NETWORK) = retry.lost(now, failure, live = false)

    @Test fun retriesAtOnceThenBacksOffUpToACapUntilTheWindowEnds() {
        var now = 5_000L
        val delays = mutableListOf(drop(now)!!)
        while (true) {
            now += delays.last()
            delays += attemptFails(now) ?: break
        }
        assertEquals(listOf(0L, 1_000L, 2_000L, 4_000L) + List(7) { 8_000L }, delays)
        assertFalse(retry.active)
        assertEquals(5_000 + AutoReconnect.WINDOW_MS, retry.deadline)
    }

    @Test fun aCallThatWasNeverLiveDoesNotRetry() {
        assertNull(attemptFails(0))
        assertFalse(retry.active)
    }

    @Test fun onlyTemporaryFailuresRetry() {
        for (failure in Failure.entries) {
            val expected = failure in listOf(Failure.NETWORK, Failure.TIMEOUT, Failure.UNAVAILABLE)
            assertEquals(failure.name, expected, AutoReconnect().lost(0, failure, live = true) != null)
        }
        drop(0)
        assertNull(attemptFails(1_000, Failure.ACCESS))
        assertFalse(retry.active)
    }

    @Test fun aReturningNetworkRestartsTheBackoffButNotTheWindow() {
        drop(0)
        repeat(4) { attemptFails(20_000) }
        retry.networkAvailable()
        assertEquals(1_000L, attemptFails(20_000))
        assertEquals(2_000L, attemptFails(21_000))
        assertEquals(AutoReconnect.WINDOW_MS, retry.deadline)
        assertNull(attemptFails(AutoReconnect.WINDOW_MS))
    }

    @Test fun aStableRecoveryOpensANewWindowButARepeatedDropContinuesTheOldOne() {
        drop(0)
        attemptFails(0)
        retry.recovered(1_000)
        assertFalse(retry.active)
        assertEquals(2_000L, drop(1_000 + AutoReconnect.STABLE_MS - 1))
        assertEquals(AutoReconnect.WINDOW_MS, retry.deadline)
        retry.recovered(59_000)
        assertNull(drop(60_000))
        assertEquals(0L, drop(69_000))
        assertEquals(69_000 + AutoReconnect.WINDOW_MS, retry.deadline)
    }

    @Test fun expiryEndsTheWindow() {
        drop(0)
        retry.expire()
        assertNull(attemptFails(1))
        assertFalse(retry.active)
    }
}
