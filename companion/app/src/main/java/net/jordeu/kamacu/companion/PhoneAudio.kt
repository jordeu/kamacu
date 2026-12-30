package net.jordeu.kamacu.companion

import android.Manifest
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.media.AudioAttributes
import android.media.AudioDeviceCallback
import android.media.AudioDeviceInfo
import android.media.AudioFocusRequest
import android.media.AudioFormat
import android.media.AudioManager
import android.media.AudioRecord
import android.media.AudioTrack
import android.media.MediaRecorder
import android.os.Process
import android.os.SystemClock
import java.nio.ByteBuffer
import java.nio.ByteOrder
import kotlin.concurrent.thread

// Android 12+ routes both halves of a communication session together, including
// the microphone on a wired, USB, classic Bluetooth or LE headset.
class PhoneAudio(
    private val context: Context,
    private val frames: AudioFrames,
    private val ready: () -> Unit,
    private val micReady: (AudioFrames.Capture) -> Unit,
    private val hungUp: () -> Unit,
    private val failed: (Failure) -> Unit,
) : AudioDeviceCallback() {
    private val manager = context.getSystemService(AudioManager::class.java)
    private val attributes = AudioAttributes.Builder()
        .setUsage(AudioAttributes.USAGE_VOICE_COMMUNICATION)
        .setContentType(AudioAttributes.CONTENT_TYPE_SPEECH)
        .build()
    private val focus = AudioFocusRequest.Builder(AudioManager.AUDIOFOCUS_GAIN_TRANSIENT)
        .setAudioAttributes(attributes)
        .setOnAudioFocusChangeListener { change ->
            if (change == AudioManager.AUDIOFOCUS_LOSS || change == AudioManager.AUDIOFOCUS_LOSS_TRANSIENT) {
                failed(Failure.AUDIO_FOCUS)
            }
        }
        .build()
    @Volatile private var closed = false
    private var focused = false
    private var selected: AudioDeviceInfo? = null
    private val hangup = HangupPress(SystemClock::elapsedRealtime)
    private val sco = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            if (closed || selected?.type != AudioDeviceInfo.TYPE_BLUETOOTH_SCO) return
            when (intent.getIntExtra(AudioManager.EXTRA_SCO_AUDIO_STATE, AudioManager.SCO_AUDIO_STATE_ERROR)) {
                AudioManager.SCO_AUDIO_STATE_CONNECTED -> if (hangup.connected()) hungUp()
                AudioManager.SCO_AUDIO_STATE_DISCONNECTED -> if (hangup.disconnected()) {
                    // Android leaves the call on the phone until asked again.
                    selected = null
                    selectDevice()
                }
            }
        }
    }
    private var recorder: Thread? = null

    private val autoMute = Settings(context).autoMute
    private val muteCue = if (autoMute.enabled) MuteCue() else null

    fun start() {
        check(manager.requestAudioFocus(focus) == AudioManager.AUDIOFOCUS_REQUEST_GRANTED)
        focused = true
        manager.mode = AudioManager.MODE_IN_COMMUNICATION
        manager.registerAudioDeviceCallback(this, null)
        selectDevice()
        context.registerReceiver(sco, IntentFilter(AudioManager.ACTION_SCO_AUDIO_STATE_UPDATED))
        worker("Kamacu speaker", Failure.SPEAKER, ::play)
    }

    fun stop() {
        closed = true
        if (!focused) return
        manager.unregisterAudioDeviceCallback(this)
        runCatching { context.unregisterReceiver(sco) } // start may have failed early
        manager.clearCommunicationDevice()
        manager.mode = AudioManager.MODE_NORMAL
        manager.abandonAudioFocusRequest(focus)
    }

    override fun onAudioDevicesAdded(added: Array<out AudioDeviceInfo>) = selectDevice()
    override fun onAudioDevicesRemoved(removed: Array<out AudioDeviceInfo>) = selectDevice()

    private fun selectDevice() {
        if (closed) return
        val choices = manager.availableCommunicationDevices
        val order = listOf(
            AudioDeviceInfo.TYPE_WIRED_HEADSET, AudioDeviceInfo.TYPE_WIRED_HEADPHONES,
            AudioDeviceInfo.TYPE_USB_HEADSET, AudioDeviceInfo.TYPE_USB_DEVICE,
            AudioDeviceInfo.TYPE_BLE_HEADSET, AudioDeviceInfo.TYPE_BLUETOOTH_SCO,
            AudioDeviceInfo.TYPE_HEARING_AID, AudioDeviceInfo.TYPE_BUILTIN_SPEAKER,
        )
        val target = order.firstNotNullOfOrNull { type -> choices.find { it.type == type } } ?: return
        if (target.id == selected?.id) return
        try {
            if (manager.setCommunicationDevice(target)) {
                if (target.type != AudioDeviceInfo.TYPE_BLUETOOTH_SCO) hangup.reset()
                selected = target
            }
        } catch (_: IllegalArgumentException) {
            // A headset can disappear between enumeration and selection.
            // Android falls back to its default route and calls us again.
        }
    }

    // One sleeping worker handles successive captures. A failed recorder can
    // be replaced on the next press without tearing down the speaker.
    fun prepareRecorder() {
        if (!closed && recorder?.isAlive != true) {
            recorder = worker("Kamacu microphone", Failure.MICROPHONE, ::record)
        }
    }

    private fun worker(name: String, failure: Failure, work: () -> Unit) =
        thread(name = name) {
            try {
                Process.setThreadPriority(Process.THREAD_PRIORITY_AUDIO)
                work()
            } catch (_: RuntimeException) {
                if (!closed) failed(failure)
            }
        }

    private fun format(channel: Int) = AudioFormat.Builder()
        .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
        .setSampleRate(SAMPLE_RATE)
        .setChannelMask(channel)
        .build()

    private fun record() {
        val channel = AudioFormat.CHANNEL_IN_MONO
        val minimum = AudioRecord.getMinBufferSize(SAMPLE_RATE, channel, AudioFormat.ENCODING_PCM_16BIT)
        val samples = ShortArray(FRAME_BYTES / 2)
        val bytes = ByteBuffer.allocate(FRAME_BYTES).order(ByteOrder.LITTLE_ENDIAN)
        val shorts = bytes.asShortBuffer()
        while (!closed) {
            val capture = frames.awaitCapture() ?: return
            capture.silence = muteCue?.let { autoMute.timer(it::start) }
            if (context.checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                throw SecurityException()
            }
            val mic = AudioRecord.Builder()
                .setAudioSource(MediaRecorder.AudioSource.VOICE_COMMUNICATION)
                .setAudioFormat(format(channel))
                .setBufferSizeInBytes(maxOf(minimum, FRAME_BYTES * 3))
                .build()
            try {
                if (closed || capture !== frames.capture) continue
                mic.startRecording()
                check(mic.recordingState == AudioRecord.RECORDSTATE_RECORDING)
                micReady(capture)
                var filled = 0
                while (!closed && capture === frames.capture) {
                    val count = mic.read(samples, filled, samples.size - filled, AudioRecord.READ_BLOCKING)
                    check(count > 0)
                    filled += count
                    if (filled == samples.size) {
                        capture.observe(samples)
                        shorts.rewind()
                        shorts.put(samples)
                        capture.submit(bytes.array())
                        filled = 0
                    }
                }
            } finally {
                mic.release()
            }
        }
    }

    private fun play() {
        val channel = AudioFormat.CHANNEL_OUT_MONO
        val minimum = AudioTrack.getMinBufferSize(SAMPLE_RATE, channel, AudioFormat.ENCODING_PCM_16BIT)
        val track = AudioTrack.Builder()
            .setAudioAttributes(attributes)
            .setAudioFormat(format(channel))
            .setBufferSizeInBytes(maxOf(minimum, FRAME_BYTES * 2))
            .setTransferMode(AudioTrack.MODE_STREAM)
            .build()
        try {
            track.play()
            check(track.playState == AudioTrack.PLAYSTATE_PLAYING)
            if (closed) return
            ready()
            // Keep the call's output route active between replies, even while
            // muted. Android uses local playback to choose a media key target.
            val silence = ByteArray(FRAME_BYTES)
            while (!closed) {
                val reply = frames.nextPlayback()
                val data = muteCue?.mixInto(reply) ?: reply ?: silence
                var offset = 0
                while (!closed && offset < data.size) {
                    val n = track.write(data, offset, data.size - offset, AudioTrack.WRITE_BLOCKING)
                    check(n > 0)
                    offset += n
                }
            }
        } finally {
            track.release()
        }
    }
}
