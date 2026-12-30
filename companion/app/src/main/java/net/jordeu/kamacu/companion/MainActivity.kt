package net.jordeu.kamacu.companion

import android.Manifest
import android.app.NotificationManager
import android.content.Intent
import android.content.pm.PackageManager
import android.content.res.ColorStateList
import android.media.AudioManager
import android.os.Build
import android.os.Bundle
import android.provider.Settings.ACTION_APPLICATION_DETAILS_SETTINGS
import android.view.View
import android.view.WindowInsets
import android.widget.ArrayAdapter
import androidx.activity.ComponentActivity
import androidx.activity.OnBackPressedCallback
import androidx.activity.addCallback
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.net.toUri
import androidx.core.view.isVisible
import androidx.core.widget.doAfterTextChanged
import net.jordeu.kamacu.companion.databinding.ActivityMainBinding

class MainActivity : ComponentActivity() {
    private lateinit var ui: ActivityMainBinding
    private lateinit var settingsBack: OnBackPressedCallback
    private var micDenied = false
    private var foreground = false
    private val saved by lazy { Settings(this) }
    private val calls get() = AudioService.calls.value ?: CallState()
    private val inboxPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        InboxAlerts.sync(this)
        updatePermissionHint(calls.sharing != null)
    }
    private val permissions = registerForActivityResult(ActivityResultContracts.RequestMultiplePermissions()) {
        micDenied = !allowed(Manifest.permission.RECORD_AUDIO)
        InboxAlerts.sync(this)
        if (!micDenied) connect() else {
            showProblem(R.string.allow_mic)
            updatePermissionHint(false)
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        ui = ActivityMainBinding.inflate(layoutInflater)
        setContentView(ui.root)
        applyCompanionInsets(ui.root)
        settingsBack = onBackPressedDispatcher.addCallback(this, enabled = false) { showSettings(false) }
        ui.settings.setOnClickListener { showSettings(true) }
        ui.catchUp.setOnClickListener { startActivity(Intent(this, CatchUpActivity::class.java)) }
        InboxAlerts.bind(this)
        InboxAlerts.pending.observe(this) { pending ->
            ui.catchUp.text = if (pending == null || pending == 0) getString(R.string.catch_up)
                else getString(R.string.catch_up_count, pending)
        }
        ui.preferences.back.setOnClickListener { showSettings(false) }
        ui.preferences.save.setOnClickListener { saveSettings() }
        ui.preferences.earphone.adapter = ArrayAdapter(
            this, android.R.layout.simple_spinner_item, ButtonMapping.entries.map { getString(it.label) },
        ).apply { setDropDownViewResource(android.R.layout.simple_spinner_dropdown_item) }
        ui.preferences.address.doAfterTextChanged { tokenHint() }
        ui.preferences.token.doAfterTextChanged { tokenHint() }
        ui.preferences.autoMute.setOnCheckedChangeListener { _, enabled ->
            ui.preferences.autoMuteTimeout.isVisible = enabled
        }
        ui.keepScreenOn.setOnCheckedChangeListener { _, enabled ->
            if (saved.keepScreenOn != enabled) saved.keepScreenOn = enabled
            updateKeepScreenOn()
        }
        ui.mic.setOnClickListener {
            val current = calls.sharing ?: return@setOnClickListener
            when (current.buttonAction) {
                ButtonAction.RECONNECT -> control(AudioService.RECONNECT)
                ButtonAction.TOGGLE_MUTE -> control(if (current.muted) AudioService.UNMUTE else AudioService.MUTE)
                ButtonAction.IGNORE -> Unit
            }
        }
        ui.restartVoice.setOnClickListener { control(AudioService.RESTART_VOICE) }
        ui.connect.setOnClickListener {
            when {
                calls.sharing != null -> control(AudioService.DISCONNECT)
                saved.address.isEmpty() -> showSettings(true)
                else -> requestAudio()
            }
        }
        ui.permission.setOnClickListener {
            startActivity(Intent(ACTION_APPLICATION_DETAILS_SETTINGS, "package:$packageName".toUri()))
        }
        AudioService.calls.observe(this) { render(it) }
        if (savedInstanceState?.getBoolean("settings") == true) showSettings(true)
    }

    override fun onSaveInstanceState(outState: Bundle) {
        outState.putBoolean("settings", ui.preferences.root.isVisible)
        super.onSaveInstanceState(outState)
    }

    override fun onResume() {
        super.onResume()
        ui.keepScreenOn.isChecked = saved.keepScreenOn
        if (micDenied && allowed(Manifest.permission.RECORD_AUDIO)) {
            micDenied = false
            ui.problem.isVisible = false
        }
        updatePermissionHint(calls.sharing != null)
    }

    override fun onTopResumedActivityChanged(isTopResumedActivity: Boolean) {
        super.onTopResumedActivityChanged(isTopResumedActivity)
        // In split screen, more than one activity can be resumed.
        foreground = isTopResumedActivity
        updateKeepScreenOn()
    }

    private fun updateKeepScreenOn() {
        val share = calls.sharing
        ui.mic.keepScreenOn = foreground && ui.home.isVisible && ui.keepScreenOn.isChecked &&
            (share?.reconnect == Reconnect.RECONNECTING || share?.ready == true && share.reconnect == Reconnect.NONE)
    }

    private fun showSettings(visible: Boolean) {
        with(ui.preferences) {
            if (visible) {
                address.setText(saved.address)
                earphone.setSelection(saved.button.ordinal)
                inboxAlerts.isChecked = saved.inboxAlerts
                val mute = saved.autoMute
                autoMute.isChecked = mute.enabled
                autoMuteSeconds.setText("%d".format(mute.seconds))
                forget.isChecked = false
                tokenHint()
                root.scrollTo(0, 0)
            } else {
                window.insetsController?.hide(WindowInsets.Type.ime())
                token.text.clear()
                address.error = null
                token.error = null
                autoMuteSeconds.error = null
            }
            root.isVisible = visible
        }
        ui.home.isVisible = !visible
        updateKeepScreenOn()
        settingsBack.isEnabled = visible
    }

    private fun tokenHint() = with(ui.preferences) {
        val exists = saved.hasToken && saved.address == Server.parse(address.text.toString())?.origin
        token.setHint(if (exists) R.string.token_saved else R.string.token_hint)
        forget.isVisible = exists && token.text.isEmpty()
        if (!forget.isVisible) forget.isChecked = false
    }

    private fun saveSettings() = with(ui.preferences) {
        val origin = Server.parse(address.text.toString())?.origin
        val entered = token.text.toString().trim()
        val seconds = autoMuteSeconds.text.toString().toIntOrNull()?.takeIf { it in AutoMuteSettings.RANGE }
        if (origin == null) {
            address.error = getString(R.string.invalid_address)
            address.requestFocus()
        } else if (Server.parse(origin, entered) == null) {
            token.error = getString(R.string.invalid_token)
            token.requestFocus()
        } else if (autoMute.isChecked && seconds == null) {
            val range = AutoMuteSettings.RANGE
            autoMuteSeconds.error = getString(R.string.invalid_auto_mute_seconds, range.first, range.last)
            autoMuteSeconds.requestFocus()
        } else {
            try {
                val mapping = ButtonMapping.entries[earphone.selectedItemPosition]
                val mute = AutoMuteSettings(autoMute.isChecked, seconds ?: saved.autoMute.seconds)
                val newServer = saved.save(origin, entered, forget.isChecked, mapping, inboxAlerts.isChecked, mute)
                showSettings(false)
                render(CallState())
                if (saved.inboxAlerts && Build.VERSION.SDK_INT >= 33 && !allowed(Manifest.permission.POST_NOTIFICATIONS)) {
                    inboxPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
                } else {
                    InboxAlerts.sync(this@MainActivity, restart = newServer)
                }
            } catch (_: Exception) {
                token.error = getString(R.string.error_settings)
                token.requestFocus()
            }
        }
    }

    private fun allowed(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

    private fun requestAudio() {
        val missing = buildList {
            if (!allowed(Manifest.permission.RECORD_AUDIO)) add(Manifest.permission.RECORD_AUDIO)
            if (Build.VERSION.SDK_INT >= 33 && !allowed(Manifest.permission.POST_NOTIFICATIONS)) {
                add(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
        if (missing.isEmpty()) connect() else permissions.launch(missing.toTypedArray())
    }

    private fun connect() {
        try {
            startForegroundService(Intent(this, AudioService::class.java).setAction(AudioService.CONNECT))
        } catch (_: RuntimeException) {
            showProblem(R.string.error_start)
        }
    }

    private fun control(command: String) {
        if (calls.id.isNotEmpty()) startService(AudioService.control(this, calls.id, command))
    }

    private fun render(current: CallState) = with(ui) {
        val share = current.sharing
        val active = share != null
        val muted = share?.muted == true
        val retry = share?.buttonAction == ButtonAction.RECONNECT
        val actionable = active && share.buttonAction != ButtonAction.IGNORE
        val setup = saved.address.isEmpty()
        volumeControlStream = if (active) AudioManager.STREAM_VOICE_CALL else AudioManager.USE_DEFAULT_STREAM_TYPE
        settings.isVisible = !active
        catchUp.isVisible = !setup
        keepScreenOn.isVisible = !setup
        updateKeepScreenOn()
        headline.setText(when {
            setup -> R.string.setup
            share == null -> R.string.mic_off
            else -> share.micTitle
        })
        description.text = when {
            setup -> getString(R.string.intro)
            share != null -> statusText(share)
            else -> saved.address
        }
        detail.isVisible = active
        detail.text = saved.address
        restartVoice.isVisible = share != null && share.voice != VoiceStatus.UNAVAILABLE &&
            share.reconnect != Reconnect.RECONNECTING
        restartVoice.isEnabled = share != null && !share.routes.paused && share.voice != VoiceStatus.RESTARTING
        restartVoice.alpha = if (restartVoice.isEnabled) 1f else 0.5f
        privacy.isVisible = !setup && !active
        connect.setText(when {
            setup -> R.string.add_server
            !active -> R.string.connect
            share.ready || share.reconnect != Reconnect.NONE -> R.string.disconnect
            else -> R.string.cancel
        })
        connect.backgroundTintList = tint(if (active) R.color.surface else R.color.accent)
        connect.setTextColor(getColor(if (active) R.color.text else R.color.background))
        val color = when {
            !actionable -> R.color.surface
            muted || retry -> R.color.accent
            else -> R.color.live
        }
        halo.backgroundTintList = tint(color)
        halo.background.alpha = if (active) 30 else 100
        mic.backgroundTintList = tint(color)
        mic.isEnabled = actionable
        mic.isFocusable = actionable
        mic.importantForAccessibility = if (actionable) View.IMPORTANT_FOR_ACCESSIBILITY_YES else View.IMPORTANT_FOR_ACCESSIBILITY_NO
        mic.contentDescription = getString(when {
            retry -> R.string.reconnect
            muted -> R.string.unmute
            else -> R.string.mute
        })
        micIcon.setImageResource(if (retry) R.drawable.ic_restart else share?.micIcon ?: R.drawable.ic_mic)
        micIcon.imageTintList = tint(if (actionable) R.color.background else R.color.accent)
        tap.isVisible = actionable
        tap.setText(when {
            retry -> R.string.reconnect_hint
            muted -> R.string.unmute_hint
            else -> R.string.mute_hint
        })
        problem.isVisible = false
        current.failure?.let { showProblem(it.explanation()) }
        updatePermissionHint(active)
    }

    private fun tint(id: Int) = ColorStateList.valueOf(getColor(id))

    private fun updatePermissionHint(active: Boolean) {
        if (micDenied) {
            ui.permission.isVisible = true
            ui.permission.setText(R.string.open_permissions)
        } else if (saved.address.isNotEmpty() && saved.inboxAlerts && !InboxAlerts.canNotify(this)) {
            ui.permission.isVisible = true
            ui.permission.setText(R.string.enable_inbox)
        } else if (active) {
            val manager = getSystemService(NotificationManager::class.java)
            ui.permission.isVisible = !manager.areNotificationsEnabled() ||
                manager.getNotificationChannel(AudioService.CHANNEL)?.importance == NotificationManager.IMPORTANCE_NONE
            ui.permission.setText(R.string.allow_notifications)
        } else {
            ui.permission.isVisible = false
        }
    }

    private fun showProblem(message: Int) {
        ui.problem.setText(message)
        ui.problem.isVisible = true
    }

    private fun Failure.explanation() = when (this) {
        Failure.NETWORK -> R.string.error_network
        Failure.CERTIFICATE -> R.string.error_tls
        Failure.ACCESS -> R.string.error_access
        Failure.BUSY -> R.string.error_busy
        Failure.UNAVAILABLE -> R.string.error_unavailable
        Failure.INVALID -> R.string.error_invalid
        Failure.TIMEOUT -> R.string.error_timeout
        Failure.ASSISTANT -> R.string.error_assistant
        Failure.EXITED -> R.string.error_exited
        Failure.VOICE -> R.string.voice_check
        Failure.MICROPHONE -> R.string.error_mic
        Failure.SPEAKER -> R.string.error_speaker
        Failure.AUDIO_FOCUS -> R.string.error_focus
        Failure.SETTINGS -> R.string.error_settings
        Failure.START -> R.string.error_start
    }
}

internal fun ComponentActivity.applyCompanionInsets(root: View) {
    root.setOnApplyWindowInsetsListener { view, insets ->
        val bars = insets.getInsets(
            WindowInsets.Type.systemBars() or WindowInsets.Type.displayCutout() or WindowInsets.Type.ime()
        )
        val width = resources.getDimensionPixelSize(R.dimen.call_width)
        val windowWidth = windowManager.currentWindowMetrics.bounds.width()
        val margin = ((windowWidth - bars.left - bars.right - width) / 2).coerceAtLeast(0)
        view.setPadding(bars.left + margin, bars.top, bars.right + margin, bars.bottom)
        insets
    }
}
