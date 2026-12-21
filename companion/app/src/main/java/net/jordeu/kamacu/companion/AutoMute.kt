package net.jordeu.kamacu.companion

import okio.ByteString
import kotlin.math.abs
import kotlin.math.sqrt

data class AutoMuteSettings(val enabled: Boolean = false, val seconds: Int = DEFAULT_SECONDS) {
    companion object {
        const val DEFAULT_SECONDS = 20
        val RANGE = 1..3600
    }

    internal fun timer(cue: () -> Unit = {}) = if (enabled) SilenceTimer(seconds * 1000L, cue) else null
}

// One timer per unmuted capture. AudioConnection serializes both directions
// and uses the same elapsed clock as the call's heartbeats.
internal class SilenceTimer(private val timeout: Long, val cue: () -> Unit) {
    private var deadline = Long.MAX_VALUE
    private var speech = SpeechDetector()

    fun reset() {
        deadline = Long.MAX_VALUE
        speech = SpeechDetector()
    }

    fun microphone(now: Long, frame: ShortArray) {
        if (speech.detect(frame) || deadline == Long.MAX_VALUE) deadline = now + timeout
    }

    // The host can continuously send silence on an open playback stream.
    // Check the original PCM before any local chime is mixed in.
    fun playback(now: Long, frame: ByteString) {
        if (deadline == Long.MAX_VALUE) return
        for (i in 0 until frame.size step 2) {
            val sample = (frame[i].toInt() and 255) or (frame[i + 1].toInt() shl 8)
            if (abs(sample) >= 16) {
                deadline = now + timeout
                return
            }
        }
    }

    fun due(now: Long) = !speech.possibleOnset && now >= deadline

    // At most one extra check per deadline. A status request started before
    // that deadline can't confirm whether the assistant is still replying.
    fun needsCheck(now: Long, lastCheck: Long) = lastCheck < deadline && due(now)
}

// Look for voiced sound above the local noise floor. Work on one 20 ms
// frame at a time, without retaining recordings or allocating per sample.
private class SpeechDetector {
    private val samples = FloatArray(FRAME_BYTES / 2 / 6)
    private var baseline = 0f
    private var rumble = 0f
    private var noise = 0f
    private var consecutive = 0
    val possibleOnset get() = consecutive == 1

    fun detect(frame: ShortArray): Boolean {
        // Average down to 8 kHz and remove DC and low-frequency rumble.
        var energy = 0f
        var index = 0
        for (i in samples.indices) {
            var sum = 0
            repeat(6) { sum += frame[index++] }
            val centered = sum / 6f - baseline
            baseline += 0.15f * centered
            val sample = centered - rumble
            rumble += 0.1f * sample
            samples[i] = sample
            energy += sample * sample
        }
        val rms = sqrt(energy / samples.size)
        val candidate = rms > maxOf(100f, 2 * noise) && periodic()
        // Learn steady background levels slowly enough to preserve syllables.
        noise += (rms - noise) * if (rms > noise) 0.025f else 0.15f
        consecutive = if (candidate) consecutive + 1 else 0
        return consecutive >= 2
    }

    // Normalized autocorrelation over the speech pitch range (80–400 Hz).
    // A loud click or broadband road noise alone has no repeating waveform.
    private fun periodic(): Boolean {
        for (lag in 20..100) {
            var product = 0f
            var energy = 0f
            for (i in lag until samples.size) {
                val a = samples[i]
                val b = samples[i - lag]
                product += a * b
                energy += a * a + b * b
            }
            if (2 * product > 0.6f * energy) return true
        }
        return false
    }
}
