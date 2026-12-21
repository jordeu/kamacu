package net.jordeu.kamacu.companion

import okio.ByteString.Companion.toByteString
import org.junit.Assert.*
import org.junit.Test
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import kotlin.math.abs

class AudioFramesTest {
    private val sent = mutableListOf<ByteArray>()
    private val frames = AudioFrames()
    private fun route(routes: Routes, muted: Boolean) = frames.route(routes, muted, sent::add)
    private val both = Routes(listening = 1, playing = 1)
    private fun samples(n: Int) = ByteArray(FRAME_BYTES) { n.toByte() }

    @Test fun muteDropsInFlightCaptureButKeepsBothQueuedAndNewReplies() {
        route(both, muted = false)
        val before = frames.capture!!
        before.submit(samples(1))
        frames.receive(samples(2).toByteString())
        route(both, muted = true)
        assertNull(frames.capture)
        before.submit(samples(3))
        frames.receive(samples(4).toByteString())
        assertArrayEquals(samples(2), frames.nextPlayback())
        assertArrayEquals(samples(4), frames.nextPlayback())
        route(both, muted = false)
        before.submit(samples(5))
        frames.capture!!.submit(samples(6))
        assertEquals(listOf(1, 6), sent.map { it[0].toInt() })
    }

    @Test fun inactiveOrUnrecognizedRoutesAreSilentInBothDirections() {
        assertNull(frames.capture)
        frames.receive(samples(1).toByteString())
        assertNull(frames.nextPlayback())
        route(both, muted = false)
        val old = frames.capture!!
        frames.receive(samples(2).toByteString())
        route(both.copy(paused = true), muted = false)
        assertNull(frames.nextPlayback())
        assertNull(frames.capture)
        route(both.copy(listening = 0), muted = false)
        assertNull(frames.capture)
        route(both.copy(playing = 0), muted = false)
        frames.receive(samples(3).toByteString())
        assertNull(frames.nextPlayback())
        old.submit(samples(4))
        frames.capture!!.submit(ByteArray(42))
        assertTrue(sent.isEmpty())
    }

    @Test fun playbackDropsInvalidAndStaleFrames() {
        route(both, muted = true)
        for (n in 0..8) frames.receive(samples(n).toByteString())
        frames.receive(ByteArray(12).toByteString())
        for (n in 4..8) assertArrayEquals(samples(n), frames.nextPlayback())
        assertNull(frames.nextPlayback())
    }

    @Test fun inboxChimePlaysImmediatelyBetweenRepliesAndOnlyOncePerBurst() {
        route(Routes(), muted = true)
        assertTrue(frames.startInboxChime(0))
        val notes = mutableListOf<Int>()
        repeat(12) {
            val frame = frames.nextPlayback()!!
            assertEquals(FRAME_BYTES, frame.size)
            val pcm = ByteBuffer.wrap(frame).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
            while (pcm.hasRemaining()) notes.add(pcm.get().toInt())
            assertFalse(frames.startInboxChime(it * 20L))
        }
        assertEquals(0, notes.first())
        assertEquals(0, notes.last())
        for (note in notes.chunked(notes.size / 2)) {
            assertTrue(note.min() < -4_000 && note.max() > 4_000)
            assertTrue(note.maxOf { abs(it) } < 6_000)
        }
        assertFalse(frames.startInboxChime(2_999))
        assertNull(frames.nextPlayback())
        assertTrue(frames.startInboxChime(3_000))
        assertNotNull(frames.nextPlayback())
        frames.close()
        assertNull(frames.nextPlayback())
        assertFalse(frames.startInboxChime(10_000))
        assertNull(frames.capture)
        assertTrue(sent.isEmpty())
    }

    @Test fun inboxChimeMixesOverQueuedSpeechWithoutOverflowOrDelayingReplies() {
        route(both, muted = false)
        val reply = ByteBuffer.allocate(FRAME_BYTES).order(ByteOrder.LITTLE_ENDIAN)
        repeat(FRAME_BYTES / 4) { reply.putShort(Short.MAX_VALUE).putShort(Short.MIN_VALUE) }
        val fullScale = reply.array().toByteString()
        frames.receive(fullScale)
        assertTrue(frames.startInboxChime(500))
        frames.capture!!.submit(samples(7))
        repeat(12) {
            frames.receive(if (it == 11) samples(42).toByteString() else fullScale)
            val frame = frames.nextPlayback()!!
            assertFalse(frame.contentEquals(reply.array()))
            val pcm = ByteBuffer.wrap(frame).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
            while (pcm.hasRemaining()) {
                assertTrue(pcm.get() > 20_000)
                assertTrue(pcm.get() < -20_000)
            }
        }
        assertArrayEquals(samples(42), frames.nextPlayback())
        assertNull(frames.nextPlayback())
        assertArrayEquals(samples(7), sent.single())
    }

    @Test fun detachDiscardsOldAudioAndKeepsLocalCuesAndTheNextCaptureSeparate() {
        route(both, muted = false)
        val stale = frames.capture!!
        frames.receive(samples(2).toByteString())
        frames.detach()
        assertNull(frames.capture)
        assertNull(frames.nextPlayback())
        frames.cue(Cue.DISCONNECTED)
        frames.cue(Cue.RECONNECTING)
        frames.cue(Cue.FAILED)
        assertTrue(frames.startInboxChime(0))
        repeat(12 + 6 + 18 + 12) { assertTrue(frames.nextPlayback()!!.any { it != 0.toByte() }) }
        assertNull(frames.nextPlayback())
        val retry = mutableListOf<ByteArray>()
        frames.route(both, muted = false, retry::add)
        frames.cue(Cue.RECONNECTED)
        stale.submit(samples(1))
        frames.capture!!.submit(samples(3))
        assertTrue(sent.isEmpty())
        assertArrayEquals(samples(3), retry.single())
        repeat(18) { assertNotNull(frames.nextPlayback()) }
        assertNull(frames.nextPlayback())
    }

    @Test fun waitingRecorderResumesForLiveMicAndExitsOnDisconnect() {
        val waiting = CompletableFuture.supplyAsync { frames.awaitCapture() }
        route(both, muted = false)
        val live = waiting.get(1, TimeUnit.SECONDS)!!
        assertSame(frames.capture, live)
        route(both, muted = true)
        val paused = CompletableFuture.supplyAsync { frames.awaitCapture() }
        frames.close()
        assertNull(paused.get(1, TimeUnit.SECONDS))
        route(both, muted = false)
        assertNull(frames.capture)
        live.submit(samples(1))
        assertTrue(sent.isEmpty())
    }
}
