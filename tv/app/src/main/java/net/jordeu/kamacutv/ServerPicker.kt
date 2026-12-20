package net.jordeu.kamacutv

import android.net.nsd.NsdManager
import android.view.LayoutInflater
import android.view.View
import android.view.inputmethod.InputMethodManager
import android.widget.Button
import android.widget.EditText
import android.widget.LinearLayout
import android.widget.TextView
import androidx.core.view.children
import androidx.core.view.isEmpty
import androidx.core.widget.doAfterTextChanged

/** Search stays in the connection form so manual entry never depends on mDNS. */
internal class ServerPicker(private val form: View) {
    private val context = form.context
    private val find = form.findViewById<Button>(R.id.find_servers)
    private val address = form.findViewById<EditText>(R.id.server)
    private val tip = form.findViewById<TextView>(R.id.setup_tip)
    private val panel = form.findViewById<View>(R.id.search_panel)
    private val progress = form.findViewById<View>(R.id.search_progress)
    private val status = form.findViewById<TextView>(R.id.search_status)
    private val results = form.findViewById<LinearLayout>(R.id.search_results)
    private var search: ServerDiscovery? = null

    init {
        find.setOnClickListener {
            if (search == null) start() else dismiss()
        }
        address.doAfterTextChanged { tip.setText(R.string.setup_tip) }
    }

    private fun start() {
        context.getSystemService(InputMethodManager::class.java).hideSoftInputFromWindow(address.windowToken, 0)
        form.findViewById<View>(R.id.error).visibility = View.GONE
        find.setText(R.string.cancel_search)
        results.removeAllViews()
        panel.visibility = View.VISIBLE
        tip.visibility = View.GONE
        progress.visibility = View.VISIBLE
        status.setText(R.string.searching)
        val manager = context.getSystemService(NsdManager::class.java) ?: return finish(true)
        val scan = ServerDiscovery(manager, ::show, ::finish)
        search = scan
        scan.start()
    }

    private fun finish(failed: Boolean) {
        search = null
        find.setText(R.string.retry_search)
        progress.visibility = View.GONE
        if (results.isEmpty()) {
            status.setText(if (failed) R.string.search_failed else R.string.search_empty)
        }
    }

    private fun show(servers: List<Server>) {
        // Keep existing buttons in place while the user is moving through results.
        val wasEmpty = results.isEmpty()
        for (row in results.children.toList()) {
            if (servers.any { it.origin == row.tag }) continue
            if (row.isFocused) find.requestFocus()
            results.removeView(row)
        }
        for (server in servers) {
            if (results.findViewWithTag<View>(server.origin) != null) continue
            val row = LayoutInflater.from(context).inflate(R.layout.server_result, results, false) as Button
            row.tag = server.origin
            row.text = server.origin
            row.setOnClickListener {
                dismiss()
                address.setText(server.origin)
                address.setSelection(address.length())
                tip.setText(if (server.usesTailscale) R.string.tailscale_hint else R.string.verify_address)
                form.findViewById<View>(R.id.connect).requestFocus()
            }
            results.addView(row)
        }
        if (wasEmpty != results.isEmpty()) {
            status.setText(if (servers.isEmpty()) R.string.searching else R.string.choose_server)
        }
    }

    fun dismiss(): Boolean {
        if (panel.visibility != View.VISIBLE) return false
        search?.stop()
        search = null
        if (results.hasFocus()) find.requestFocus()
        results.removeAllViews()
        panel.visibility = View.GONE
        tip.visibility = View.VISIBLE
        find.setText(R.string.find_servers)
        return true
    }
}
