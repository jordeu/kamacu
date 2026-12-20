package net.jordeu.kamacutv

import android.annotation.SuppressLint
import android.app.AlertDialog
import android.graphics.Color
import android.os.Bundle
import android.view.Gravity
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.view.inputmethod.EditorInfo
import android.view.inputmethod.InputMethodManager
import android.webkit.CookieManager
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebStorage
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.TextView
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.addCallback
import androidx.core.content.edit

class MainActivity : ComponentActivity() {
    private val preferences by lazy { getSharedPreferences("tv", MODE_PRIVATE) }
    private val prepareDisplay by lazy { assets.open("display.js").bufferedReader().use { it.readText() } }
    private var page: WebView? = null
    private var server: Server? = null
    private var picker: ServerPicker? = null
    private var ready = false
    private var pointer: Pointer? = null
    private var lastScroll = 0L
    private var pressed = false
    private val longPress = Runnable {
        pressed = false
        controls()
    }
    private val loadTimeout = Runnable { setup(R.string.server_error) }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        onBackPressedDispatcher.addCallback {
            val view = page
            when {
                pointer != null -> removePointer()
                view == null -> if (picker?.dismiss() != true) finish()
                !ready -> setup()
                else -> view.evaluateJavascript(
                    "window.KamacuTV?.back() === true"
                ) { handled -> if (page === view && handled != "true") finish() }
            }
        }
        val saved = Server.fromInput(preferences.getString("origin", "") ?: "")
        if (saved == null) setup() else open(saved)
    }

    private fun setup(message: Int = 0) {
        closePage()
        setContentView(R.layout.setup)
        val address = findViewById<EditText>(R.id.server)
        val error = findViewById<TextView>(R.id.error)
        val connect = findViewById<Button>(R.id.connect)
        // The Streamer resizes this viewport without reporting IME insets.
        val brand = findViewById<View>(R.id.brand)
        val tip = findViewById<View>(R.id.setup_tip)
        val panel = findViewById<View>(R.id.search_panel)
        val subtitle = findViewById<View>(R.id.subtitle)
        findViewById<View>(R.id.setup).addOnLayoutChangeListener { form, _, top, _, bottom, _, _, _, _ ->
            val compact = bottom - top < 390 * form.resources.displayMetrics.density
            form.post {
                brand.visibility = if (compact) View.GONE else View.VISIBLE
                tip.visibility = if (compact || panel.isShown) View.GONE else View.VISIBLE
                subtitle.visibility = if (compact && error.isShown) View.GONE else View.VISIBLE
            }
        }
        address.setText(server?.origin ?: preferences.getString("origin", ""))
        address.setSelection(address.length())
        picker = ServerPicker(findViewById(R.id.setup))
        if (message != 0) {
            error.setText(message)
            error.visibility = View.VISIBLE
        }
        connect.setOnClickListener {
            picker?.dismiss()
            val target = Server.fromInput(address.text.toString())
            if (target == null) {
                error.setText(R.string.invalid_address)
                error.visibility = View.VISIBLE
                address.requestFocus()
            } else {
                getSystemService(InputMethodManager::class.java).hideSoftInputFromWindow(address.windowToken, 0)
                open(target)
            }
        }
        address.setOnEditorActionListener { _, action, _ ->
            if (action == EditorInfo.IME_ACTION_DONE) {
                connect.requestFocus()
                connect.performClick()
            } else false
        }
        if (preferences.contains("origin")) {
            findViewById<Button>(R.id.forget).apply {
                visibility = View.VISIBLE
                setOnClickListener {
                    preferences.edit { remove("origin") }
                    server = null
                    CookieManager.getInstance().removeAllCookies(null)
                    WebStorage.getInstance().deleteAllData()
                    setup()
                }
            }
        }
        if (address.length() == 0) findViewById<Button>(R.id.find_servers).requestFocus() else connect.requestFocus()
    }

    @SuppressLint("SetJavaScriptEnabled") // Kamacu is a React SPA. Navigation is confined to the configured server.
    private fun open(target: Server) {
        closePage()
        server = target
        val view = WebView(this)
        // Intercept on the parent. WebView dispatches some remote keys
        // internally before its View.OnKeyListener gets a chance to see them.
        val root = object : FrameLayout(this) {
            override fun dispatchKeyEvent(event: KeyEvent): Boolean =
                (ready && page === view && handleRemote(view, event)) || super.dispatchKeyEvent(event)
        }
        val loading = TextView(this).apply {
            text = getString(R.string.connecting, target.origin)
            gravity = Gravity.CENTER
            textSize = 19f
            setBackgroundColor(Color.rgb(13, 15, 19))
        }
        page = view
        view.setBackgroundColor(Color.rgb(13, 15, 19))
        view.settings.apply {
            userAgentString += " KamacuTV/1"
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
            mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            setSupportMultipleWindows(true) // No WebChromeClient to create popups or grant web permissions.
        }
        CookieManager.getInstance().setAcceptThirdPartyCookies(view, false)
        view.webViewClient = object : WebViewClient() {
            override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
                if (!request.isForMainFrame || target.permitsNavigation(request.url.toString())) return false
                Toast.makeText(this@MainActivity, R.string.external_blocked, Toast.LENGTH_SHORT).show()
                return true
            }

            override fun onPageStarted(view: WebView, url: String, favicon: android.graphics.Bitmap?) {
                if (page !== view) return
                ready = false
                view.removeCallbacks(loadTimeout)
                if (!target.permitsNavigation(url)) {
                    view.stopLoading()
                    setup(R.string.server_error)
                    return
                }
                loading.visibility = View.VISIBLE
                view.postDelayed(loadTimeout, 25000)
            }

            override fun onPageFinished(view: WebView, url: String) {
                if (page !== view || ready || !target.permitsNavigation(url)) return
                view.evaluateJavascript(prepareDisplay) { supported ->
                    if (page !== view || ready || !target.permitsNavigation(view.url.orEmpty())) return@evaluateJavascript
                    if (supported != "true") {
                        setup(R.string.server_update)
                        return@evaluateJavascript
                    }
                    view.removeCallbacks(loadTimeout)
                    preferences.edit { putString("origin", target.origin) }
                    loading.visibility = View.GONE
                    view.requestFocus()
                    view.evaluateJavascript("window.KamacuTV?.menu()", null)
                    ready = true
                }
            }

            override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
                if (page === view && request.isForMainFrame) {
                    val tailnet = target.usesTailscale && error.errorCode == ERROR_HOST_LOOKUP
                    setup(if (tailnet) R.string.tailscale_error else R.string.server_error)
                }
            }

            override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
                if (page === view && request.isForMainFrame) setup(R.string.server_error)
            }

            override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
                if (page === view) setup(R.string.server_error)
                return true
            }
        }
        root.addView(view)
        root.addView(loading)
        setContentView(root)
        view.loadUrl(target.origin + "/")
    }

    private fun controls() {
        val view = page ?: return
        var openingPress = true
        val actions = listOf<Pair<Int, () -> Unit>>(
            R.string.to_navigation to { view.evaluateJavascript("window.KamacuTV?.menu()", null) },
            R.string.pointer to {
                pointer = Pointer(view).also { (view.parent as FrameLayout).addView(it) }
                Toast.makeText(this, R.string.pointer_help, Toast.LENGTH_SHORT).show()
            },
            R.string.reload to { server?.let(::open) },
            R.string.change_server to { setup() },
            R.string.exit to { finish() },
        )
        AlertDialog.Builder(this).setTitle(R.string.tv_controls)
            // The dialog may receive the tail of the key press that opened
            // it. Wait for a new press before selecting an action.
            .setOnKeyListener { _, key, event ->
                if (key != KeyEvent.KEYCODE_DPAD_CENTER || !openingPress) return@setOnKeyListener false
                val fresh = event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0
                if (fresh || event.action == KeyEvent.ACTION_UP) openingPress = false
                !fresh
            }
            .setItems(actions.map { getString(it.first) }.toTypedArray()) { _, index ->
                if (page === view) actions[index].second()
            }.show()
    }

    private fun scroll(view: WebView, event: KeyEvent, up: Boolean) {
        if (event.action != KeyEvent.ACTION_DOWN) return
        if (event.repeatCount > 0 && event.eventTime - lastScroll < 200) return
        lastScroll = event.eventTime
        val direction = if (up) "up" else "down"
        view.evaluateJavascript("window.KamacuTV?.scroll?.('$direction')", null)
    }

    private fun handleRemote(view: WebView, event: KeyEvent): Boolean {
        // Channel keys are not consistently forwarded as page keys by WebView.
        // Dispatch to the top-level page even when focus is inside an iframe.
        when (event.keyCode) {
            KeyEvent.KEYCODE_PAGE_UP, KeyEvent.KEYCODE_CHANNEL_UP -> {
                scroll(view, event, true)
                return true
            }
            KeyEvent.KEYCODE_PAGE_DOWN, KeyEvent.KEYCODE_CHANNEL_DOWN -> {
                scroll(view, event, false)
                return true
            }
        }
        val center = event.keyCode == KeyEvent.KEYCODE_DPAD_CENTER
        pointer?.let { cursor ->
            if (center) {
                if (event.repeatCount == 0) cursor.touch(if (event.action == KeyEvent.ACTION_DOWN) MotionEvent.ACTION_DOWN else MotionEvent.ACTION_UP)
                return true
            }
            if (event.keyCode in KeyEvent.KEYCODE_DPAD_UP..KeyEvent.KEYCODE_DPAD_RIGHT) {
                if (event.action == KeyEvent.ACTION_DOWN && !cursor.move(event.keyCode, event.repeatCount)) {
                    scroll(view, event, event.keyCode == KeyEvent.KEYCODE_DPAD_UP)
                }
                return true
            }
        }
        if (!center) return false
        // Delay Select until key-up so a long press can never activate a
        // destructive button underneath the TV controls.
        if (event.action == KeyEvent.ACTION_DOWN && event.repeatCount == 0) {
            pressed = true
            view.postDelayed(longPress, ViewConfiguration.getLongPressTimeout().toLong())
        } else if (event.action == KeyEvent.ACTION_DOWN && event.isLongPress && pressed) {
            view.removeCallbacks(longPress)
            longPress.run()
        } else if (event.action == KeyEvent.ACTION_UP) {
            view.removeCallbacks(longPress)
            val select = pressed && !event.isCanceled
            pressed = false
            if (select) {
                view.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_DOWN, KeyEvent.KEYCODE_ENTER))
                view.dispatchKeyEvent(KeyEvent(KeyEvent.ACTION_UP, KeyEvent.KEYCODE_ENTER))
            }
        }
        return true
    }

    private fun removePointer() {
        pointer?.let {
            it.touch(MotionEvent.ACTION_CANCEL)
            (it.parent as? FrameLayout)?.removeView(it)
        }
        pointer = null
    }

    private fun closePage() {
        picker?.dismiss()
        picker = null
        ready = false
        removePointer()
        val old = page ?: return
        page = null
        pressed = false
        old.removeCallbacks(longPress)
        old.removeCallbacks(loadTimeout)
        (old.parent as? FrameLayout)?.removeView(old)
        old.destroy()
    }

    override fun onResume() {
        super.onResume()
        page?.onResume()
    }

    override fun onPause() {
        picker?.dismiss()
        pressed = false
        page?.removeCallbacks(longPress)
        removePointer()
        page?.onPause()
        super.onPause()
    }

    override fun onDestroy() {
        closePage()
        super.onDestroy()
    }
}
