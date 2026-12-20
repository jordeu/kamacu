package net.jordeu.kamacu.companion

enum class VoiceStatus { UNAVAILABLE, READY, RESTARTING, CHECK_TERMINAL, NOT_CONFIGURED }

// One per audio connection. Only the assistant's own stream transitions
// matter. Silent PCM, phone mute and activity in other sessions are unrelated.
internal class VoiceRecovery {
    var status = VoiceStatus.READY
        private set
    private var listening = false
    private var armed = false
    private var missingSince: Long? = null
    private var nextAuto = 0L
    private var attempts = 0
    private var deadline = 0L

    fun routes(now: Long, listener: Boolean, playing: Boolean, paused: Boolean) {
        if (paused) {
            missingSince = null
            return
        }
        if (listener && !listening) {
            status = VoiceStatus.READY
            armed = true
            attempts = 0
        }
        listening = listener
        if (listener || playing || !armed) {
            missingSince = null
        } else if (missingSince == null) {
            missingSince = now
        }
    }

    fun due(now: Long, muted: Boolean): Boolean {
        if (status == VoiceStatus.RESTARTING && now >= deadline) status = VoiceStatus.CHECK_TERMINAL
        val since = missingSince ?: return false
        return !muted && status == VoiceStatus.READY && now >= nextAuto && now - since >= 10_000
    }

    fun begin(now: Long, force: Boolean) {
        status = VoiceStatus.RESTARTING
        armed = false
        missingSince = null
        deadline = now + 20_000
        nextAuto = now + 60_000
        if (!force) attempts++
    }

    fun result(now: Long, force: Boolean, delivery: String) {
        // A fresh listener can arrive over the socket before the HTTP reply.
        if (status != VoiceStatus.RESTARTING) return
        status = when {
            delivery == "submitted" -> VoiceStatus.RESTARTING
            delivery == "not_configured" -> VoiceStatus.NOT_CONFIGURED
            // Only a refused automatic request guarantees zero input. Give
            // a busy terminal two more chances, never replay a lost reply.
            !force && delivery == "not_ready" && attempts < 3 -> {
                armed = true
                nextAuto = now + 10_000
                VoiceStatus.READY
            }
            else -> VoiceStatus.CHECK_TERMINAL
        }
    }
}
