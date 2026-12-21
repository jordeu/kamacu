package net.jordeu.kamacu.companion

import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.PI
import kotlin.math.sin

// Two equal 80 ms beeps with a 60 ms gap. Use the existing call output, so
// the cue follows the headset even with the screen locked or no playing route.
internal class MuteCue {
    private companion object {
        const val NOTE = SAMPLE_RATE * 80 / 1000
        const val GAP = SAMPLE_RATE * 60 / 1000
        val beep = ShortArray(NOTE) { i ->
            val envelope = sin(PI * i / (NOTE - 1))
            (6000 * envelope * sin(2 * PI * 550 * i / SAMPLE_RATE)).toInt().toShort()
        }
    }

    @Volatile private var position = 2 * NOTE + GAP

    fun start() { position = 0 }

    // Only the speaker advances the cue. A simultaneous alert or a new reply
    // still plays on time, with headroom for the beep.
    fun mixInto(reply: ByteArray?): ByteArray? {
        val offset = position
        if (offset >= 2 * NOTE + GAP) return reply
        position = offset + FRAME_BYTES / 2
        if (offset in NOTE until NOTE + GAP) return reply
        val frame = reply ?: ByteArray(FRAME_BYTES)
        val pcm = ByteBuffer.wrap(frame).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
        val start = offset % (NOTE + GAP)
        for (i in 0 until pcm.capacity()) {
            pcm.put(i, (pcm[i] * 4 / 5 + beep[start + i]).toShort())
        }
        return frame
    }
}
