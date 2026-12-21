package net.jordeu.kamacu.companion

import android.app.AlertDialog
import android.app.NotificationManager
import android.content.Intent
import android.content.res.ColorStateList
import android.media.AudioManager
import android.os.Bundle
import android.view.View
import android.view.WindowInsets
import android.widget.RadioButton
import android.widget.TextView
import androidx.activity.ComponentActivity
import androidx.activity.viewModels
import androidx.core.view.isVisible
import androidx.core.widget.doAfterTextChanged
import net.jordeu.kamacu.companion.CatchUpModel.Page
import net.jordeu.kamacu.companion.databinding.CatchUpBinding

class CatchUpActivity : ComponentActivity() {
    private val model by viewModels<CatchUpModel>()
    private lateinit var ui: CatchUpBinding

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        ui = CatchUpBinding.inflate(layoutInflater)
        setContentView(ui.root)
        applyCompanionInsets(ui.root)
        InboxAlerts.bind(this)
        if (savedInstanceState == null) clearAlert()
        ui.back.setOnClickListener { finish() }
        ui.previous.setOnClickListener { model.step(-1) }
        ui.skip.setOnClickListener { model.step(1) }
        ui.again.setOnClickListener {
            clearAlert()
            model.restart()
        }
        ui.retry.setOnClickListener { model.load() }
        ui.reviewed.setOnClickListener { model.reviewed() }
        ui.submit.setOnClickListener { model.submit(dismiss = false) }
        ui.dismiss.setOnClickListener {
            val current = model.page.value
            AlertDialog.Builder(this)
                .setTitle(R.string.dismiss_title)
                .setMessage(R.string.dismiss_body)
                .setNegativeButton(R.string.cancel, null)
                .setPositiveButton(R.string.dismiss_message) { _, _ ->
                    if (model.page.value === current) model.submit(dismiss = true)
                }.show()
        }
        ui.answer.doAfterTextChanged { input ->
            val page = model.page.value as? Page.Reading ?: return@doAfterTextChanged
            if (page.editable && page.draft.custom) {
                page.draft.text = input.toString()
                replyButton(page)
            }
        }
        ui.mic.setOnClickListener {
            val call = AudioService.calls.value ?: return@setOnClickListener
            val sharing = call.sharing ?: return@setOnClickListener
            val action = if (sharing.muted) AudioService.UNMUTE else AudioService.MUTE
            startService(AudioService.control(this, call.id, action))
        }
        AudioService.calls.observe(this) { call ->
            ui.mic.isVisible = call.sharing?.buttonAction == ButtonAction.TOGGLE_MUTE
            volumeControlStream = if (ui.mic.isVisible) AudioManager.STREAM_VOICE_CALL else AudioManager.USE_DEFAULT_STREAM_TYPE
            val muted = call.sharing?.muted == true
            ui.mic.contentDescription = getString(if (muted) R.string.unmute else R.string.mute)
            ui.mic.setImageResource(if (muted) R.drawable.ic_mic_off else R.drawable.ic_mic)
            ui.mic.imageTintList = ColorStateList.valueOf(getColor(if (muted) R.color.accent else R.color.live))
        }
        model.page.observe(this, ::render)
    }

    override fun onStart() {
        super.onStart()
        model.checkServer()
    }

    private fun clearAlert() = getSystemService(NotificationManager::class.java).cancel(InboxAlerts.ALERT)

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        clearAlert()
        // An arrival during a pass must not replace the message being edited.
        if (model.page.value == Page.End) model.restart()
    }

    private fun render(page: Page) = with(ui) {
        val current = page as? Page.Reading
        val end = page == Page.End
        val hasMessage = model.index < model.total
        progress.show(if (hasMessage) getString(R.string.progress, model.index + 1, model.total) else "")
        val problem = (page as? Page.Problem)?.text ?: current?.failure
        notice.show(when {
            problem != null -> getString(problem)
            current?.changed == true -> getString(R.string.changed_message)
            else -> ""
        })
        retry.isVisible = problem != null
        again.isVisible = end
        again.setText(if (model.total == 0) R.string.new_pass else R.string.start_new_pass)
        controls.isVisible = model.total > 0
        previous.isEnabled = model.index > 0 && !model.sending
        previous.alpha = if (previous.isEnabled) 1f else 0.3f
        skip.isVisible = hasMessage
        skip.isEnabled = !model.sending
        submit.isVisible = current != null && (current.message.choices.isNotEmpty() || current.message.canWrite)
        reviewed.isVisible = current?.changed == true
        dismiss.isVisible = current != null
        dismiss.isEnabled = current?.editable == true
        choices.removeAllViews()
        if (current == null) {
            source.isVisible = false
            title.show(when {
                end -> getString(if (model.total == 0) R.string.all_caught_up else R.string.pass_complete)
                page == Page.Loading -> getString(R.string.checking_inbox)
                else -> ""
            })
            reading.show(if (end) getString(if (model.total == 0) R.string.nothing_waiting else R.string.pass_summary) else "")
            expand.isVisible = false
            fullContext.isVisible = false
            question.isVisible = false
            hint.isVisible = false
            answer.isVisible = false
        } else {
            showMessage(current)
        }
        if (!model.sending) {
            window.insetsController?.hide(WindowInsets.Type.ime())
            scroll.scrollTo(0, 0)
        }
    }

    private fun showMessage(page: Page.Reading) = with(ui) {
        val message = page.message
        val draft = page.draft
        source.show(message.source)
        title.text = message.title.ifBlank { getString(if (message.completion) R.string.completion_label else R.string.message_label) }
        val text = message.explanation.ifBlank { message.context }
        reading.show(text.takeUnless { it == title.text.toString() }.orEmpty())
        fun context() {
            expand.setText(if (draft.expanded) R.string.hide_context else R.string.read_context)
            fullContext.show(if (draft.expanded && expand.isVisible) message.context else "")
        }
        expand.isVisible = message.context.isNotEmpty() && message.context != text
        expand.setOnClickListener {
            draft.expanded = !draft.expanded
            context()
        }
        context()
        question.show(when {
            message.completion && (message.question.isBlank() || message.question == "Work completed") ->
                getString(R.string.completion_question)
            message.question.isBlank() -> getString(R.string.question_label)
            else -> message.question
        })

        fun choice(key: String?, label: String) {
            val button = layoutInflater.inflate(R.layout.choice, choices, false) as RadioButton
            button.id = View.generateViewId()
            button.text = label
            button.isEnabled = page.editable
            button.isChecked = if (key == null) draft.custom else !draft.custom && draft.option == key
            button.setOnClickListener {
                draft.custom = key == null
                draft.option = key
                replyButton(page)
                if (draft.custom) {
                    answer.requestFocus()
                    answer.post { window.insetsController?.show(WindowInsets.Type.ime()) }
                } else {
                    window.insetsController?.hide(WindowInsets.Type.ime())
                }
            }
            choices.addView(button)
        }
        for (option in message.choices) {
            choice(option.id, if (option.recommended) getString(R.string.recommended, option.label) else option.label)
        }
        if (message.canWrite && message.choices.isNotEmpty()) choice(null, getString(R.string.custom))
        if (answer.text.toString() != draft.text) answer.setText(draft.text)
        answer.isEnabled = page.editable
        replyButton(page)
    }

    private fun replyButton(page: Page.Reading) = with(ui) {
        val message = page.message
        val draft = page.draft
        val custom = message.canWrite && draft.custom
        answer.isVisible = custom
        hint.show(when {
            message.uncertain -> getString(R.string.check_delivery)
            !message.canWrite && message.choices.isEmpty() -> getString(R.string.terminal_only)
            !custom -> message.choices.find { it.id == draft.option }?.details.orEmpty()
            draft.text.trim().toByteArray().size > 16_000 -> getString(R.string.answer_too_long)
            message.notification -> getString(R.string.notification_reply)
            message.completion -> getString(R.string.follow_up)
            else -> ""
        })
        submit.setText(when {
            page.sending -> R.string.sending
            custom -> R.string.send_reply
            else -> R.string.confirm
        })
        submit.isEnabled = page.editable && draft.reply(message) != null
        submit.alpha = if (submit.isEnabled) 1f else 0.45f
    }

    private fun TextView.show(value: String) {
        isVisible = value.isNotBlank()
        if (text.toString() != value) text = value
    }
}
