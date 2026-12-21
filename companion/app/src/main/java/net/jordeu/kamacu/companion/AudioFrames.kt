package net.jordeu.kamacu.companion

import okio.ByteString
import java.util.concurrent.ArrayBlockingQueue
import java.util.concurrent.locks.ReentrantLock
import kotlin.concurrent.withLock

const val SAMPLE_RATE = 48_000
const val FRAME_BYTES = SAMPLE_RATE * 2 / 50 // 20 ms of signed little-endian mono PCM16

data class Routes(val listening: Int = 0, val playing: Int = 0, val paused: Boolean = false)

// Only a current capture can submit a frame. A mute/unmute pair or a route
// change during a blocking AudioRecord.read must discard even partial input.
class AudioFrames(private val send: (ByteArray) -> Unit) {
    private val lock = ReentrantLock()
    private val recording = lock.newCondition()
    private var closed = false
    @Volatile internal var observeMic: ((Capture, ShortArray) -> Unit)? = null
    @Volatile
    var capture: Capture? = null
        private set
    private var playing = false
    private val speakers = ArrayBlockingQueue<ByteString>(5)
    private var nextAlertAt = 0L
    @Volatile private var chime: InboxChime? = null

    inner class Capture {
        fun submit(frame: ByteArray) = lock.withLock {
            if (this === capture && frame.size == FRAME_BYTES) send(frame)
        }

        @Volatile internal var silence: SilenceTimer? = null

        // Never call the connection under the frame lock. It takes its own
        // lock before checking the capture is still current.
        internal fun observe(samples: ShortArray) {
            if (silence != null && samples.size == FRAME_BYTES / 2) observeMic?.invoke(this, samples)
        }
    }

    // Let the recorder thread sleep until an agent needs an unmuted mic.
    fun awaitCapture(): Capture? = lock.withLock {
        while (!closed && capture == null) recording.await()
        capture
    }

    fun route(routes: Routes, muted: Boolean) = lock.withLock {
        if (closed) return
        if (muted || routes.paused || routes.listening == 0) {
            capture = null
        } else if (capture == null) {
            capture = Capture()
            recording.signal()
        }
        playing = !routes.paused && routes.playing > 0
        if (!playing) speakers.clear()
    }

    fun close() = lock.withLock {
        closed = true
        capture = null
        playing = false
        chime = null
        speakers.clear()
        recording.signalAll()
    }

    fun receive(frame: ByteString) = lock.withLock {
        if (!playing || frame.size != FRAME_BYTES) return
        if (!speakers.offer(frame)) {
            speakers.poll()
            speakers.offer(frame)
        }
    }

    // Signal the first arrival immediately. Both the chime and vibration
    // share this per-call limit. Nothing queues up to play later.
    fun startInboxChime(now: Long): Boolean = lock.withLock {
        if (closed || chime != null || now < nextAlertAt) return false
        chime = InboxChime()
        nextAlertAt = now + 3_000
        true
    }

    // Only the speaker thread advances the chime. Mix after dequeue so it
    // starts on the next 20 ms frame, including between replies and on mute.
    fun nextPlayback(): ByteArray? {
        val reply = speakers.poll()?.toByteArray()
        val current = chime ?: return reply
        val frame = reply ?: ByteArray(FRAME_BYTES)
        current.mixInto(frame)
        if (current.finished) chime = null
        return frame
    }
}
