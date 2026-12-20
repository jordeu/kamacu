package net.jordeu.kamacu.companion

import kotlinx.coroutines.suspendCancellableCoroutine
import okhttp3.Call
import okhttp3.Callback
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import org.json.JSONArray
import org.json.JSONException
import org.json.JSONObject
import java.io.IOException
import kotlin.coroutines.resumeWithException

class InboxHttpError(val code: Int) : IOException("Inbox HTTP $code")

// A timeout carries no snapshot, which is different from an empty Inbox.
data class PendingPage(val cursor: Long, val ids: Set<String>?)

class InboxTracker {
    var pending: Set<String>? = null
        private set

    fun update(page: PendingPage): Set<String> {
        val ids = page.ids ?: return emptySet()
        val before = pending
        pending = ids
        // New on this device means newly visible. Edits and moves stay quiet.
        return if (before == null) emptySet() else ids - before
    }
}

class InboxApi(private val server: Server, private val client: OkHttpClient = Server.client) {
    // snapshot=1 is the entire visible queue in Catch up order, including
    // removals. Only fetch the full text of the message being reviewed.
    suspend fun pending(since: Long? = null): PendingPage {
        val previous = since ?: 0L
        val seconds = if (since == null) 0 else 30
        val path = "/api/inbox/pending/changes?snapshot=1&since=$previous&duration_seconds=$seconds"
        return request(server.request(path)) { json ->
            val cursor = json.getLong("next_cursor")
            val changed = json.getBoolean("changed")
            if (cursor < previous || (!changed && cursor != previous)) {
                throw JSONException("Invalid Inbox cursor")
            }
            val items = json.getJSONArray("items")
            val snapshot = if (changed || since == null) {
                buildSet<String> { for (i in 0 until items.length()) add(items.getJSONObject(i).messageId()) }
            } else null
            PendingPage(cursor, snapshot)
        }
    }

    suspend fun message(id: String): InboxMessage =
        request(server.request("/api/inbox/${checkedId(id)}?pending=1")) { InboxMessage.parse(it, id) }

    suspend fun respond(message: InboxMessage, response: InboxResponse): Boolean {
        val action = if (response == InboxResponse.Dismiss) "dismiss" else "answer"
        val body = response.payload(message).toString()
        return request(server.post("/api/inbox/${checkedId(message.id)}/$action", body)) { result ->
            val returned = result.getJSONObject("question")
            val outcome = result.getString("outcome")
            returned.messageId() == message.id && returned.getLong("revision") == message.revision &&
                if (action == "dismiss") outcome == "dismissed" && returned.getString("status") == "dismissed"
                else outcome == "accepted" && returned.getString("status") == "answered"
        }
    }

    // Decode on the OkHttp thread. Closing the screen or stopping alerts
    // also cancels a blocked socket read.
    private suspend fun <T> request(builder: Request.Builder, decode: (JSONObject) -> T): T =
        suspendCancellableCoroutine { continuation ->
            val call = client.newCall(builder.build())
            continuation.invokeOnCancellation { call.cancel() }
            call.enqueue(object : Callback {
                override fun onFailure(call: Call, e: IOException) = continuation.resumeWithException(e)

                override fun onResponse(call: Call, response: Response) {
                    continuation.resumeWith(runCatching {
                        response.use {
                            if (!it.isSuccessful) throw InboxHttpError(it.code)
                            val source = it.body.source()
                            if (source.request(4 * 1024 * 1024L + 1)) throw IOException("Inbox reply too large")
                            decode(JSONObject(source.readUtf8()))
                        }
                    })
                }
            })
        }
}

private val idPattern = Regex("[A-Za-z0-9_-]{1,128}")
private fun checkedId(id: String) = id.takeIf { idPattern.matches(it) } ?: throw JSONException("Invalid Inbox ID")
private fun JSONObject.messageId() = checkedId(get("id") as? String ?: "")

data class InboxChoice(val id: String, val label: String, val recommended: Boolean, val details: String)

data class InboxMessage(
    val id: String,
    val revision: Long,
    val source: String,
    val title: String,
    val explanation: String,
    val context: String,
    val question: String,
    val choices: List<InboxChoice>,
    val canWrite: Boolean,
    val completion: Boolean,
    val notification: Boolean,
    val uncertain: Boolean,
) {
    companion object {
        fun parse(json: JSONObject, expected: String): InboxMessage = with(json) {
            val id = messageId()
            val revision = getLong("revision")
            if (id != expected || revision < 1) throw JSONException("Invalid Inbox message")
            if (getString("status") != "pending" || optBoolean("hidden") || !isNull("snoozed_until")) {
                throw InboxHttpError(404)
            }
            val completion = optString("kind") == "completion"
            val notification = optString("origin") == "notification"
            val uncertain = optString("answer_source") == "inbox_agent" && optString("delivery_status") == "uncertain"
            val mode = optString("delivery_mode")
            val canChoose = !uncertain && (completion || mode != "terminal")
            val options = optJSONArray("options") ?: JSONArray()
            val choices = buildList<InboxChoice> {
                if (canChoose) for (i in 0 until options.length()) {
                    val option = options.getJSONObject(i)
                    val key = option.getString("id")
                    val label = option.getString("label")
                    if (key.isBlank() || label.isBlank() || any { it.id == key }) throw JSONException("Invalid choice")
                    if (completion && key != "exit" &&
                        (optLong("task_id") == 0L || key !in listOf("move_to_review", "move_to_done"))) continue
                    val action = option.optJSONObject("action")
                    val steps = action?.optJSONArray("actions")
                    val details = buildList {
                        add(option.optString("action_summary"))
                        add(action?.optJSONObject("guards")?.optString("review_seed").orEmpty())
                        if (steps != null) for (step in 0 until steps.length()) {
                            add(steps.getJSONObject(step).optString("instructions"))
                        }
                    }.filter(String::isNotBlank).distinct().joinToString("\n\n")
                    add(InboxChoice(key, label, option.optBoolean("recommended"), details))
                }
            }
            val source = listOf(optString("project_name"), optString("task_title"), optString("source_name"))
                .filter(String::isNotBlank).distinct().joinToString(" · ")
            val title = listOf("summary", "abstract", "task_title").firstNotNullOfOrNull {
                optString(it).trim().takeIf(String::isNotEmpty)
            }.orEmpty()
            InboxMessage(
                id, revision, source, title,
                optString("explanation").trim(), optString("context").trim(), optString("question").trim(),
                choices, canChoose && (completion || mode != "claude_question"), completion, notification, uncertain,
            )
        }
    }
}

sealed interface InboxResponse {
    data object Dismiss : InboxResponse
    data class Choice(val id: String) : InboxResponse
    data class Custom(val answer: String) : InboxResponse

    fun payload(message: InboxMessage): JSONObject {
        val body = JSONObject().put("revision", message.revision)
        return when (this) {
            Dismiss -> body
            is Choice -> {
                require(message.choices.any { it.id == id })
                body.put("option_id", id)
            }
            is Custom -> {
                val text = answer.trim()
                require(message.canWrite && text.toByteArray().size in 1..16_000)
                body.put("answer", text)
            }
        }
    }
}
