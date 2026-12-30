package net.jordeu.kamacu.companion

// What a retry must carry over from the connection it replaces.
data class Resume(val muted: Boolean, val voiceRequested: Boolean)

// Decide when to retry a live call that dropped by accident. The service owns
// the timers, so this stays a plain state machine on the elapsed clock.
internal class AutoReconnect {
    var active = false
        private set
    var deadline = 0L
        private set
    private var attempts = 0
    private var recoveredAt: Long? = null

    // Return the delay before the next attempt, or null to give up. Only a
    // call that was live can open a window.
    fun lost(now: Long, failure: Failure, live: Boolean): Long? {
        if (!active) {
            if (!live) return null
            // A connection that keeps dropping right after it recovers
            // continues the same window instead of retrying forever.
            val recovered = recoveredAt
            if (recovered == null || now - recovered >= STABLE_MS) {
                attempts = 0
                deadline = now + WINDOW_MS
            }
            active = true
        }
        if (now >= deadline || failure !in TRANSIENT) {
            active = false
            return null
        }
        val delay = if (attempts == 0) 0 else minOf(1_000L shl minOf(attempts - 1, 10), MAX_DELAY_MS)
        attempts++
        return delay
    }

    // The caller retries right away. If that fails, back off from 1 s again.
    fun networkAvailable() { attempts = 1 }

    fun recovered(now: Long) {
        active = false
        recoveredAt = now
    }

    fun expire() { deadline = 0 }

    fun stop() { active = false }

    companion object {
        // Leave room for a 30 s outage, up to 10 s until the host releases
        // the old socket, and up to 20 s for the assistant to listen again.
        const val WINDOW_MS = 60_000L
        const val STABLE_MS = 10_000L
        private const val MAX_DELAY_MS = 8_000L

        // Retrying cannot fix credentials, another device sharing audio, a
        // stopped assistant or phone audio errors.
        private val TRANSIENT = setOf(Failure.NETWORK, Failure.TIMEOUT, Failure.UNAVAILABLE)
    }
}
