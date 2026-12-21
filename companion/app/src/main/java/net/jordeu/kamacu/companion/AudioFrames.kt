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
class AudioFrames {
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
    private val chimes = ArrayBlockingQueue<Chime>(4)

    inner class Capture(private val send: (ByteArray) -> Unit) {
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

    fun route(routes: Routes, muted: Boolean, send: (ByteArray) -> Unit) = lock.withLock {
        if (closed) return
        if (muted || routes.paused || routes.listening == 0) {
            capture = null
        } else if (capture == null) {
            capture = Capture(send)
            recording.signal()
        }
        playing = !routes.paused && routes.playing > 0
        if (!playing) speakers.clear()
    }

    // Drop both directions of the old socket. The recorder sleeps and the
    // local playback route remains available for media keys and status cues.
    fun detach() = lock.withLock {
        capture = null
        playing = false
        speakers.clear()
    }

    fun close() = lock.withLock {
        closed = true
        detach()
        chimes.clear()
        recording.signalAll()
    }

    fun receive(frame: ByteString) = lock.withLock {
        if (!playing || frame.size != FRAME_BYTES) return
        if (!speakers.offer(frame)) {
            speakers.poll()
            speakers.offer(frame)
        }
    }

    // Keep a fast result from cutting off the reconnecting note. Call cues
    // are independent of the Inbox burst limit.
    internal fun cue(cue: Cue) = lock.withLock {
        if (!closed) chimes.offer(Chime(cue))
    }

    fun startInboxChime(now: Long): Boolean = lock.withLock {
        if (closed || now < nextAlertAt || !chimes.offer(Chime(Cue.INBOX))) return false
        nextAlertAt = now + 3_000
        true
    }

    // Only the speaker thread advances the chime. Mix after dequeue so it
    // starts on the next 20 ms frame, including between replies and on mute.
    fun nextPlayback(): ByteArray? {
        val reply = speakers.poll()?.toByteArray()
        val current = chimes.peek() ?: return reply
        val frame = reply ?: ByteArray(FRAME_BYTES)
        current.mixInto(frame)
        if (current.finished) chimes.poll()
        return frame
    }
}
