package net.jordeu.kamacutv

import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Build
import android.os.Handler
import android.os.Looper
import androidx.annotation.RequiresApi

/** One user-initiated search. All state and UI updates run on the main thread. */
internal class ServerDiscovery(
    private val manager: NsdManager,
    private val update: (List<Server>) -> Unit,
    private val finished: (failed: Boolean) -> Unit,
) {
    private val main = Handler(Looper.getMainLooper())
    private var active = false
    private val timeout = Runnable { finish(false) }
    private val instances = linkedMapOf<String, Instance>()
    private val pending = ArrayDeque<Instance>()
    private var resolving = false

    private class Instance(val info: NsdServiceInfo) {
        var server: Server? = null
        var unsubscribe: (() -> Unit)? = null
    }

    private val listener = object : NsdManager.DiscoveryListener {
        override fun onDiscoveryStarted(type: String) = Unit
        override fun onDiscoveryStopped(type: String) = post { finish(false) }
        override fun onStartDiscoveryFailed(type: String, code: Int) = post { finish(true) }
        override fun onStopDiscoveryFailed(type: String, code: Int) = post { finish(true) }
        override fun onServiceLost(info: NsdServiceInfo) = post { remove(info.serviceName) }
        override fun onServiceFound(info: NsdServiceInfo) = post {
            if (!info.serviceType.trim('.').equals(Server.SERVICE_TYPE, ignoreCase = true)) return@post
            if (instances.size >= 12 || info.serviceName in instances) return@post
            val instance = Instance(info)
            instances[info.serviceName] = instance
            if (Build.VERSION.SDK_INT >= 34) {
                watch(instance)
            } else {
                pending.addLast(instance)
                resolveNext()
            }
        }
    }

    fun start() {
        active = true
        main.postDelayed(timeout, 12_000)
        try {
            manager.discoverServices(Server.SERVICE_TYPE, NsdManager.PROTOCOL_DNS_SD, listener)
        } catch (_: RuntimeException) {
            finish(true)
        }
    }

    fun stop() {
        if (!active) return
        active = false
        main.removeCallbacks(timeout)
        runCatching { manager.stopServiceDiscovery(listener) }
        instances.values.forEach { it.unsubscribe?.invoke() }
        instances.clear()
        pending.clear()
    }

    private fun finish(failed: Boolean) {
        if (!active) return
        stop()
        finished(failed)
    }

    private fun post(action: () -> Unit) {
        main.post { if (active) action() }
    }

    private fun remove(name: String) {
        val instance = instances.remove(name) ?: return
        instance.unsubscribe?.invoke()
        pending.remove(instance)
        if (instance.server != null) publish()
    }

    private fun resolved(instance: Instance, result: NsdServiceInfo) {
        if (instances[instance.info.serviceName] !== instance) return
        instance.server = Server.fromDiscovery(result.port, result.attributes)
        publish()
    }

    private fun publish() {
        update(instances.values.mapNotNull { it.server }.distinctBy { it.origin })
    }

    @RequiresApi(34)
    private fun watch(instance: Instance) {
        val callback = object : NsdManager.ServiceInfoCallback {
            override fun onServiceInfoCallbackUnregistered() = Unit
            override fun onServiceInfoCallbackRegistrationFailed(code: Int) {
                if (active && instances[instance.info.serviceName] === instance) remove(instance.info.serviceName)
            }
            override fun onServiceLost() {
                if (active && instances[instance.info.serviceName] === instance) remove(instance.info.serviceName)
            }
            override fun onServiceUpdated(info: NsdServiceInfo) {
                if (active) resolved(instance, info)
            }
        }
        try {
            manager.registerServiceInfoCallback(instance.info, { main.post(it) }, callback)
            instance.unsubscribe = { runCatching { manager.unregisterServiceInfoCallback(callback) } }
        } catch (_: RuntimeException) {
            remove(instance.info.serviceName)
        }
    }

    // Older NSD implementations allow only one outstanding resolution.
    @Suppress("DEPRECATION")
    private fun resolveNext() {
        if (resolving || pending.isEmpty()) return
        val instance = pending.removeFirst()
        resolving = true
        val callback = object : NsdManager.ResolveListener {
            override fun onResolveFailed(info: NsdServiceInfo, code: Int) = post {
                resolving = false
                resolveNext()
            }
            override fun onServiceResolved(info: NsdServiceInfo) = post {
                resolving = false
                resolved(instance, info)
                resolveNext()
            }
        }
        try {
            manager.resolveService(instance.info, callback)
        } catch (_: RuntimeException) {
            resolving = false
            resolveNext()
        }
    }
}
