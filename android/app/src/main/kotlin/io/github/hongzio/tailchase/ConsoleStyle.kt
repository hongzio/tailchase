package io.github.hongzio.tailchase

import android.app.AlertDialog
import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Canvas
import android.graphics.ColorFilter
import android.graphics.Paint
import android.graphics.Path
import android.graphics.PixelFormat
import android.graphics.Typeface
import android.graphics.drawable.Drawable
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.LayerDrawable
import android.graphics.drawable.StateListDrawable
import android.os.Build
import android.view.Gravity
import android.view.View
import android.widget.Button
import android.widget.CompoundButton
import android.widget.EditText
import android.widget.Spinner
import android.widget.TextView
import kotlin.math.roundToInt

internal enum class ConsoleButton { PRIMARY, SECONDARY, TAB, WARNING }

internal class ConsoleStyle(private val context: Context) {
    val black = context.getColor(R.color.console_black)
    val shell = context.getColor(R.color.console_shell)
    val green = context.getColor(R.color.console_green)
    val cyan = context.getColor(R.color.console_cyan)
    val amber = context.getColor(R.color.console_amber)
    val muted = context.getColor(R.color.console_muted)
    val border = context.getColor(R.color.console_border)
    private val greenSurface = context.getColor(R.color.console_green_surface)
    private val mono = context.resources.getFont(R.font.jetbrains_mono)
    private val bold = Typeface.create(mono, Typeface.BOLD)

    fun dp(value: Int): Int = (value * context.resources.displayMetrics.density).roundToInt()

    fun text(view: TextView, size: Float, color: Int = green, strong: Boolean = false) {
        view.typeface = if (strong) bold else mono
        view.textSize = size
        view.setTextColor(color)
        view.includeFontPadding = false
    }

    fun frame(fill: Int = shell, outline: Int = border): GradientDrawable = GradientDrawable().apply {
        setColor(fill)
        setStroke(1, outline)
    }

    fun action(view: Button, variant: ConsoleButton, compact: Boolean = false) {
        val accent = when (variant) {
            ConsoleButton.PRIMARY, ConsoleButton.TAB -> green
            ConsoleButton.SECONDARY -> cyan
            ConsoleButton.WARNING -> amber
        }
        val prominent = variant == ConsoleButton.PRIMARY
        val tab = variant == ConsoleButton.TAB
        val inset = if (prominent || tab) dp(4) else 0
        val inverted = face(accent, accent, inset, prominent || tab)
        val states = arrayOf(
            intArrayOf(-android.R.attr.state_enabled),
            intArrayOf(android.R.attr.state_pressed),
            intArrayOf(android.R.attr.state_hovered),
            intArrayOf(android.R.attr.state_focused),
            intArrayOf(android.R.attr.state_selected),
            intArrayOf(),
        )
        view.backgroundTintList = null
        view.background = StateListDrawable().apply {
            addState(states[0], face(shell, border, inset))
            addState(states[1], inverted)
            addState(states[2], face(accent, accent, inset, prominent || tab))
            addState(states[3], face(shell, accent, inset, prominent || tab))
            addState(states[4], face(greenSurface, accent, inset, true))
            addState(states[5], face(
                if (prominent) greenSurface else shell,
                if (prominent || variant == ConsoleButton.WARNING) accent else border,
                inset,
                prominent,
            ))
        }
        if (Build.VERSION.SDK_INT < 28 && (prominent || tab)) view.setLayerType(View.LAYER_TYPE_SOFTWARE, null)
        view.stateListAnimator = null
        view.minWidth = 0
        view.minimumWidth = 0
        view.minHeight = dp(48)
        view.minimumHeight = dp(48)
        view.setPadding(dp(if (compact) 4 else 10) + inset, dp(6), dp(if (compact) 4 else 10) + inset, dp(6))
        view.gravity = Gravity.CENTER
        view.isAllCaps = true
        view.letterSpacing = if (compact) 0f else 0.04f
        text(view, if (compact) 11f else 12f, accent, true)
        view.setTextColor(ColorStateList(states, intArrayOf(muted, black, black, accent, accent, accent)))
    }

    fun input(view: EditText) {
        view.backgroundTintList = null
        view.background = StateListDrawable().apply {
            addState(intArrayOf(android.R.attr.state_focused), frame(black, cyan))
            addState(intArrayOf(), frame(black))
        }
        text(view, 13f)
        view.setHintTextColor(muted)
        view.highlightColor = 0x5500E5FF
        view.minHeight = dp(48)
        view.setPadding(dp(12), dp(10), dp(12), dp(10))
    }

    fun spinner(view: Spinner) {
        val caret = requireNotNull(context.getDrawable(R.drawable.ic_console_caret))
        view.backgroundTintList = null
        view.background = LayerDrawable(arrayOf(frame(black), caret)).apply {
            setLayerGravity(1, Gravity.END or Gravity.CENTER_VERTICAL)
            setLayerWidth(1, dp(16))
            setLayerHeight(1, dp(16))
            setLayerInsetEnd(1, dp(12))
        }
        view.setPopupBackgroundDrawable(context.getDrawable(R.drawable.bg_console_panel))
        view.minimumHeight = dp(48)
    }

    fun check(view: CompoundButton) {
        text(view, 13f)
        view.buttonTintList = null
        view.buttonDrawable = StateListDrawable().apply {
            addState(intArrayOf(android.R.attr.state_checked), CheckMark(dp(24), dp(4), cyan, black, true))
            addState(intArrayOf(), CheckMark(dp(24), dp(4), border, black, false))
        }
        view.compoundDrawablePadding = dp(6)
        view.minHeight = dp(48)
    }

    fun selectable(): Drawable = StateListDrawable().apply {
        addState(intArrayOf(android.R.attr.state_pressed), frame(greenSurface, green))
        addState(intArrayOf(android.R.attr.state_hovered), frame(greenSurface, green))
        addState(intArrayOf(android.R.attr.state_focused), frame(greenSurface, cyan))
        addState(intArrayOf(), frame(shell))
    }

    fun styleDialog(dialog: AlertDialog, warning: Boolean) {
        dialog.window?.apply {
            setBackgroundDrawable(frame(shell, if (warning) amber else border))
            val metrics = context.resources.displayMetrics
            setLayout(minOf(dp(540), (metrics.widthPixels * 0.92f).roundToInt()), android.view.WindowManager.LayoutParams.WRAP_CONTENT)
        }
        dialog.findViewById<TextView>(android.R.id.message)?.let { text(it, 14f, if (warning) amber else green) }
        dialog.getButton(AlertDialog.BUTTON_POSITIVE)?.let {
            action(it, if (warning) ConsoleButton.WARNING else ConsoleButton.PRIMARY)
        }
        dialog.getButton(AlertDialog.BUTTON_NEGATIVE)?.let { action(it, ConsoleButton.SECONDARY) }
        dialog.getButton(AlertDialog.BUTTON_NEUTRAL)?.let { action(it, ConsoleButton.SECONDARY) }
    }

    private fun face(fill: Int, outline: Int, inset: Int, glow: Boolean = false): Drawable =
        if (inset == 0 && !glow) frame(fill, outline) else GlowFrame(fill, outline, inset, if (glow) dp(6) else 0)
}

private class CheckMark(
    private val size: Int,
    private val inset: Int,
    private val outline: Int,
    private val background: Int,
    private val checked: Boolean,
) : Drawable() {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val mark = Path()

    override fun getIntrinsicWidth(): Int = size
    override fun getIntrinsicHeight(): Int = size

    override fun draw(canvas: Canvas) {
        val left = bounds.left + inset + 0.5f
        val top = bounds.top + inset + 0.5f
        val right = bounds.right - inset - 0.5f
        val bottom = bounds.bottom - inset - 0.5f
        paint.style = Paint.Style.FILL
        paint.color = if (checked) outline else background
        canvas.drawRect(left, top, right, bottom, paint)
        paint.style = Paint.Style.STROKE
        paint.strokeWidth = 1f
        paint.color = outline
        canvas.drawRect(left, top, right, bottom, paint)
        if (checked) {
            val width = right - left
            val height = bottom - top
            mark.reset()
            mark.moveTo(left + width * 0.22f, top + height * 0.52f)
            mark.lineTo(left + width * 0.42f, top + height * 0.72f)
            mark.lineTo(left + width * 0.78f, top + height * 0.30f)
            paint.color = background
            paint.strokeWidth = width / 10f
            canvas.drawPath(mark, paint)
        }
    }

    override fun setAlpha(alpha: Int) = Unit
    override fun setColorFilter(filter: ColorFilter?) = Unit

    @Deprecated("Drawable opacity is no longer used.")
    override fun getOpacity(): Int = PixelFormat.TRANSLUCENT
}

private class GlowFrame(
    private val fill: Int,
    private val outline: Int,
    private val inset: Int,
    private val radius: Int,
) : Drawable() {
    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    private var alpha = 255

    override fun draw(canvas: Canvas) {
        val left = bounds.left + inset + 0.5f
        val top = bounds.top + inset + 0.5f
        val right = bounds.right - inset - 0.5f
        val bottom = bounds.bottom - inset - 0.5f
        if (right <= left || bottom <= top) return
        paint.style = Paint.Style.FILL
        paint.color = fill
        paint.alpha = alpha
        if (radius > 0) paint.setShadowLayer(radius.toFloat(), 0f, 0f, (outline and 0x00FFFFFF) or 0x65000000)
        canvas.drawRect(left, top, right, bottom, paint)
        paint.clearShadowLayer()
        paint.style = Paint.Style.STROKE
        paint.strokeWidth = 1f
        paint.color = outline
        paint.alpha = alpha
        canvas.drawRect(left, top, right, bottom, paint)
    }

    override fun setAlpha(alpha: Int) {
        this.alpha = alpha
        invalidateSelf()
    }

    override fun setColorFilter(filter: ColorFilter?) {
        paint.colorFilter = filter
        invalidateSelf()
    }

    @Deprecated("Drawable opacity is no longer used.")
    override fun getOpacity(): Int = PixelFormat.TRANSLUCENT
}
