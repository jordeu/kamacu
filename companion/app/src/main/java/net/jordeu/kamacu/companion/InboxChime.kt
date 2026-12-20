package net.jordeu.kamacu.companion

import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.PI
import kotlin.math.sin

// Two ascending 120 ms notes. Generate them once, off the speaker thread.
// The same envelope fades the notes in and out and leaves just enough room
// for them in a full-scale reply (at most 18% attenuation, about 1.7 dB).
internal class InboxChime {
    private companion object {
        const val NOTE = SAMPLE_RATE * 120 / 1000
        const val ATTACK = SAMPLE_RATE / 100
        val level = FloatArray(NOTE) { i ->
            0.18f * minOf(i.toFloat() / ATTACK, (NOTE - 1 - i).toFloat() / (NOTE - 1 - ATTACK))
        }
        val tones = FloatArray(2 * NOTE) { i ->
            val hz = if (i < NOTE) 880 else 1175
            val phase = 2 * PI * hz * (i % NOTE) / SAMPLE_RATE
            Short.MAX_VALUE * level[i % NOTE] * sin(phase).toFloat()
        }
    }

    private var position = 0
    val finished get() = position == tones.size

    fun mixInto(frame: ByteArray) {
        val pcm = ByteBuffer.wrap(frame).order(ByteOrder.LITTLE_ENDIAN).asShortBuffer()
        for (i in 0 until pcm.capacity()) {
            val speech = pcm[i] * (1 - level[position % NOTE])
            pcm.put(i, (speech + tones[position]).toInt().toShort())
            position++
        }
    }
}
