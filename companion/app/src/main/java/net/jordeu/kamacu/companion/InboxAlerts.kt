package net.jordeu.kamacu.companion

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import androidx.activity.ComponentActivity
import androidx.core.app.NotificationCompat
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.LiveData
import androidx.lifecycle.MutableLiveData
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

// One change feed shared by the two screens and the call. With no visible
// screen and no call we cancel the long poll and forget the baseline.
object InboxAlerts {
    const val ALERT = 3
    private const val CHANNEL = "inbox_messages"
    private val scope = CoroutineScope(Dispatchers.Main.immediate)
    private var watch: Job? = null
    private var screens = 0
    private var inCall = false
    private val count = MutableLiveData<Int?>()
    val pending: LiveData<Int?> = count

    fun bind(activity: ComponentActivity) {
        activity.lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onStart(owner: LifecycleOwner) {
                screens++
                sync(activity)
            }

            override fun onStop(owner: LifecycleOwner) {
                screens--
                sync(activity)
            }
        })
    }

    fun call(context: Context, active: Boolean) {
        inCall = active
        sync(context)
    }

    fun canNotify(context: Context): Boolean {
        val manager = context.getSystemService(NotificationManager::class.java)
        return manager.areNotificationsEnabled() &&
            manager.getNotificationChannel(CHANNEL)?.importance != NotificationManager.IMPORTANCE_NONE
    }

    fun sync(context: Context, restart: Boolean = false) {
        val app = context.applicationContext
        val settings = Settings(app)
        val enabled = settings.inboxAlerts && settings.address.isNotEmpty() && canNotify(app)
        val manager = app.getSystemService(NotificationManager::class.java)
        val needed = enabled && (screens > 0 || inCall)
        if (!needed || restart) {
            watch?.cancel()
            watch = null
            count.value = null
            manager.cancel(ALERT)
        }
        if (!needed || watch?.isActive == true) return
        val server = runCatching { settings.server() }.getOrNull() ?: return
        manager.createNotificationChannel(
            NotificationChannel(CHANNEL, app.getString(R.string.inbox_alerts), NotificationManager.IMPORTANCE_DEFAULT)
        )
        watch = scope.launch { listen(app, manager, InboxApi(server)) }
    }

    private suspend fun listen(app: Context, manager: NotificationManager, api: InboxApi) {
        var tracker = InboxTracker()
        var cursor: Long? = null
        var retry = 2_000L
        val alerted = mutableSetOf<String>()
        while (currentCoroutineContext().isActive && canNotify(app)) {
            val page = try {
                api.pending(cursor)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (e is InboxHttpError && e.code == 400 && cursor != null) {
                    // A restored database can have a lower cursor.
                    tracker = InboxTracker()
                    cursor = null
                    alerted.clear()
                    manager.cancel(ALERT)
                    continue
                }
                // Failed reads never imply an empty Inbox. Retain the last
                // successful set so reconnecting does not duplicate alerts.
                delay(retry)
                retry = (retry * 2).coerceAtMost(60_000L)
                continue
            }
            if (!canNotify(app)) break
            val arrivals = tracker.update(page)
            val pending = tracker.pending.orEmpty()
            if (count.value != pending.size) count.value = pending.size
            // One notification can cover several arrivals. Keep it until the
            // last is handled, even if another device answers the newest first.
            if (arrivals.isNotEmpty()) {
                if (alerted.isNotEmpty() && manager.activeNotifications.none { it.id == ALERT }) {
                    alerted.clear() // The previous alert was opened or swiped away.
                }
                alerted.addAll(arrivals)
                notify(app, manager)
            }
            if (alerted.retainAll(pending) && alerted.isEmpty()) manager.cancel(ALERT)
            // Avoid a tight loop if a proxy answers a long poll immediately.
            if (cursor == page.cursor) delay(1_000)
            cursor = page.cursor
            retry = 2_000L
        }
    }

    // The notification carries no server address, message text or reply.
    // Opening it goes directly to a native pass after unlock.
    private fun notify(app: Context, manager: NotificationManager) {
        val open = PendingIntent.getActivity(
            app, 0, Intent(app, CatchUpActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP),
            PendingIntent.FLAG_IMMUTABLE
        )
        val alert = NotificationCompat.Builder(app, CHANNEL)
            .setSmallIcon(R.drawable.ic_inbox)
            .setContentTitle(app.getString(R.string.new_message))
            .setContentText(app.getString(R.string.open_inbox))
            .setCategory(NotificationCompat.CATEGORY_MESSAGE)
            .setSilent(inCall)
            .setContentIntent(open)
            .addAction(R.drawable.ic_inbox, app.getString(R.string.catch_up), open)
            .setAutoCancel(true)
            .build()
        manager.notify(ALERT, alert)
    }
}
