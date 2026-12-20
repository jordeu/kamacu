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
    @Volatile
    var capture: Capture? = null
        private set
    private var playing = false
    private val speakers = ArrayBlockingQueue<ByteString>(5)

    inner class Capture {
        fun submit(frame: ByteArray) = lock.withLock {
            if (this === capture && frame.size == FRAME_BYTES) send(frame)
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

    fun nextPlayback(): ByteArray? = speakers.poll()?.toByteArray()
}
