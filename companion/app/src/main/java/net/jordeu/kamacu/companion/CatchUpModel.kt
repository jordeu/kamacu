package net.jordeu.kamacu.companion

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.LiveData
import androidx.lifecycle.MutableLiveData
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import javax.net.ssl.SSLException

// Never put Inbox text, answers or credentials in saved instance state. The
// ViewModel retains a pass across rotation, including an in-flight reply.
class CatchUpModel(application: Application) : AndroidViewModel(application) {
    class Draft(var revision: Long?, var custom: Boolean) {
        var option: String? = null
        var text = ""
        var expanded = false

        fun reply(message: InboxMessage): InboxResponse? {
            if (message.revision != revision) return null
            val key = option
            return when {
                custom && message.canWrite && text.trim().toByteArray().size in 1..16_000 -> InboxResponse.Custom(text)
                !custom && key != null && message.choices.any { it.id == key } -> InboxResponse.Choice(key)
                else -> null
            }
        }
    }

    sealed interface Page {
        data object Loading : Page
        data object End : Page
        data class Problem(val text: Int) : Page
        data class Reading(
            val message: InboxMessage, val draft: Draft, val sending: Boolean = false, val failure: Int? = null,
        ) : Page {
            val changed get() = failure == null && draft.revision != message.revision
            val editable get() = !changed && !sending && failure == null
        }
    }

    private val saved = Settings(application)
    private var api: InboxApi? = null
    private var version = -1L
    private val drafts = mutableMapOf<String, Draft>()
    private var ids: List<String>? = null
    private var request: Job? = null
    private val current = MutableLiveData<Page>(Page.Loading)
    val page: LiveData<Page> = current
    var index = 0
        private set
    val total get() = ids?.size ?: 0
    val sending get() = (current.value as? Page.Reading)?.sending == true

    // Another screen may have switched hosts or replaced the proxy token
    // while this pass was in the back stack. Never carry a draft across.
    fun checkServer(): Boolean {
        if (version == saved.serverVersion) return true
        request?.cancel()
        current.value = Page.Loading
        restart()
        return false
    }

    fun restart() {
        if (sending) return
        index = 0
        ids = null
        drafts.clear()
        version = saved.serverVersion
        api = runCatching { saved.server()?.let { InboxApi(it) } }.getOrNull()
        load()
    }

    fun step(amount: Int) {
        if (sending || index + amount !in 0..total) return
        index += amount
        load()
    }

    fun load() {
        if (sending) return
        request?.cancel()
        val inbox = api
        if (inbox == null) {
            current.value = Page.Problem(R.string.error_settings)
            return
        }
        current.value = Page.Loading
        request = viewModelScope.launch {
            try {
                // Capture all IDs once. Skips are local and arrivals wait for
                // the next pass. Recheck visibility every time we visit an ID.
                if (ids == null) ids = inbox.pending().ids.orEmpty().toList()
                val id = ids?.getOrNull(index)
                if (id == null) current.value = Page.End
                else present(inbox.message(id))
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                current.value = Page.Problem(errorText(e))
            }
        }
    }

    private fun present(message: InboxMessage) {
        val draft = drafts.getOrPut(message.id) {
            Draft(message.revision, message.canWrite && message.choices.isEmpty())
        }
        if (draft.revision != message.revision) {
            draft.option = null
            draft.custom = message.canWrite && (draft.text.isNotEmpty() || message.choices.isEmpty())
        }
        current.value = Page.Reading(message, draft)
    }

    fun reviewed() {
        val page = current.value as? Page.Reading ?: return
        if (page.changed) {
            page.draft.revision = page.message.revision
            present(page.message)
        }
    }

    fun submit(dismiss: Boolean) {
        val page = current.value as? Page.Reading ?: return
        if (!page.editable || !checkServer()) return
        val answer = if (dismiss) InboxResponse.Dismiss else page.draft.reply(page.message) ?: return
        val inbox = api ?: return
        current.value = page.copy(sending = true)
        request = viewModelScope.launch {
            var writing = false
            try {
                // Check even if this screen sat in the background. The POST
                // also carries the original revision to close the race.
                val fresh = inbox.message(page.message.id)
                if (!checkServer()) return@launch
                if (fresh != page.message) {
                    page.draft.revision = null
                    present(fresh)
                    return@launch
                }
                writing = true
                if (inbox.respond(fresh, answer)) {
                    drafts.remove(fresh.id)
                    index++
                    request = null
                    current.value = Page.Loading
                    load()
                } else {
                    // Includes stale_revision, already_resolved and snoozed.
                    // Never advance just because the HTTP status was 200.
                    page.draft.revision = null
                    writing = false
                    present(inbox.message(fresh.id))
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                // Retain the draft. Only an explicit refresh may re-enable Send.
                val error = if (writing) R.string.delivery_unknown else errorText(e)
                current.value = page.copy(failure = error)
            }
        }
    }

    private fun errorText(e: Exception) = when {
        e is SSLException -> R.string.error_tls
        e is InboxHttpError && e.code in listOf(401, 403) -> R.string.inbox_access
        e is InboxHttpError && e.code == 404 && total > 0 -> R.string.no_longer_pending
        else -> R.string.cannot_load_inbox
    }
}
