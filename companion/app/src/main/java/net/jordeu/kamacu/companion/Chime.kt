package net.jordeu.kamacu.companion

import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.math.PI
import kotlin.math.sin

private const val NOTE = SAMPLE_RATE * 120 / 1000
private const val ATTACK = SAMPLE_RATE / 100
private val level = FloatArray(NOTE) { i ->
    0.18f * minOf(i.toFloat() / ATTACK, (NOTE - 1 - i).toFloat() / (NOTE - 1 - ATTACK))
}

// Generate once, off the speaker thread. Each note lasts six audio frames.
internal enum class Cue(vararg hz: Int) {
    INBOX(880, 1175),
    DISCONNECTED(740, 370),
    RECONNECTING(620),
    RECONNECTED(520, 780, 1040),
    FAILED(330, 330, 330),
    MUTED(660, 495),
    UNMUTED(495, 660);

    val tones = FloatArray(hz.size * NOTE) { i ->
        val phase = 2 * PI * hz[i / NOTE] * (i % NOTE) / SAMPLE_RATE
        Short.MAX_VALUE * level[i % NOTE] * sin(phase).toFloat()
    }
}

// The same envelope fades the notes in and out and leaves just enough room
// for them in a full-scale reply (at most 18% attenuation, about 1.7 dB).
internal class Chime(cue: Cue) {
    private val tones = cue.tones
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
