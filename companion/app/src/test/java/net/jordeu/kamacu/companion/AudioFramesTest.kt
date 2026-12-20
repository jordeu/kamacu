package net.jordeu.kamacu.companion

import okio.ByteString.Companion.toByteString
import org.junit.Assert.*
import org.junit.Test
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit

class AudioFramesTest {
    private val sent = mutableListOf<ByteArray>()
    private val frames = AudioFrames { sent.add(it) }
    private val both = Routes(listening = 1, playing = 1)
    private fun samples(n: Int) = ByteArray(FRAME_BYTES) { n.toByte() }

    @Test fun muteDropsInFlightCaptureButKeepsBothQueuedAndNewReplies() {
        frames.route(both, muted = false)
        val before = frames.capture!!
        before.submit(samples(1))
        frames.receive(samples(2).toByteString())
        frames.route(both, muted = true)
        assertNull(frames.capture)
        before.submit(samples(3))
        frames.receive(samples(4).toByteString())
        assertArrayEquals(samples(2), frames.nextPlayback())
        assertArrayEquals(samples(4), frames.nextPlayback())
        frames.route(both, muted = false)
        before.submit(samples(5))
        frames.capture!!.submit(samples(6))
        assertEquals(listOf(1, 6), sent.map { it[0].toInt() })
    }

    @Test fun inactiveOrUnrecognizedRoutesAreSilentInBothDirections() {
        assertNull(frames.capture)
        frames.receive(samples(1).toByteString())
        assertNull(frames.nextPlayback())
        frames.route(both, muted = false)
        val old = frames.capture!!
        frames.receive(samples(2).toByteString())
        frames.route(both.copy(paused = true), muted = false)
        assertNull(frames.nextPlayback())
        assertNull(frames.capture)
        frames.route(both.copy(listening = 0), muted = false)
        assertNull(frames.capture)
        frames.route(both.copy(playing = 0), muted = false)
        frames.receive(samples(3).toByteString())
        assertNull(frames.nextPlayback())
        old.submit(samples(4))
        frames.capture!!.submit(ByteArray(42))
        assertTrue(sent.isEmpty())
    }

    @Test fun playbackDropsInvalidAndStaleFrames() {
        frames.route(both, muted = true)
        for (n in 0..8) frames.receive(samples(n).toByteString())
        frames.receive(ByteArray(12).toByteString())
        for (n in 4..8) assertArrayEquals(samples(n), frames.nextPlayback())
        assertNull(frames.nextPlayback())
    }

    @Test fun waitingRecorderResumesForLiveMicAndExitsOnDisconnect() {
        val waiting = CompletableFuture.supplyAsync { frames.awaitCapture() }
        frames.route(both, muted = false)
        val live = waiting.get(1, TimeUnit.SECONDS)!!
        assertSame(frames.capture, live)
        frames.route(both, muted = true)
        val paused = CompletableFuture.supplyAsync { frames.awaitCapture() }
        frames.close()
        assertNull(paused.get(1, TimeUnit.SECONDS))
        frames.route(both, muted = false)
        assertNull(frames.capture)
        live.submit(samples(1))
        assertTrue(sent.isEmpty())
    }
}
