package net.jordeu.kamacutv

import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Paint
import android.os.SystemClock
import android.view.KeyEvent
import android.view.MotionEvent
import android.view.View
import android.webkit.WebView

// Fallback for non-focusable controls, including inside sandboxed HTML
// previews. Use ordinary WebView touch events without inspecting the iframe.
class Pointer(private val page: WebView) : View(page.context) {
    private val density = resources.displayMetrics.density
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    private var cx = page.width / 2f
    private var cy = page.height / 2f
    private var pressedAt = 0L

    // At a vertical edge, continuing in the same direction pages the content.
    // A held OK remains a real drag and must never trigger a second scroll.
    fun move(key: Int, repeat: Int): Boolean {
        val step = (if (repeat < 5) 6 else 18) * density
        when (key) {
            KeyEvent.KEYCODE_DPAD_LEFT -> cx -= step
            KeyEvent.KEYCODE_DPAD_RIGHT -> cx += step
            KeyEvent.KEYCODE_DPAD_UP -> cy -= step
            KeyEvent.KEYCODE_DPAD_DOWN -> cy += step
            else -> return false
        }
        val overEdge = cy < 1f || cy > page.height - 1f
        cx = cx.coerceIn(1f, page.width - 1f)
        cy = cy.coerceIn(1f, page.height - 1f)
        if (pressedAt != 0L) touch(MotionEvent.ACTION_MOVE)
        invalidate()
        return !overEdge || pressedAt != 0L
    }

    fun touch(action: Int) {
        val now = SystemClock.uptimeMillis()
        if (action == MotionEvent.ACTION_DOWN) pressedAt = now
        if (pressedAt == 0L) return
        val event = MotionEvent.obtain(pressedAt, now, action, cx, cy, 0)
        page.dispatchTouchEvent(event)
        event.recycle()
        if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) pressedAt = 0L
        invalidate()
    }

    override fun onDraw(canvas: Canvas) {
        paint.color = Color.BLACK
        canvas.drawCircle(cx, cy, 9 * density, paint)
        paint.color = Color.WHITE
        canvas.drawCircle(cx, cy, 7 * density, paint)
        paint.color = if (pressedAt == 0L) 0xFFFF862E.toInt() else Color.BLACK
        canvas.drawCircle(cx, cy, 5 * density, paint)
    }
}
