package com.nexus.overlay

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.graphics.PixelFormat
import android.os.Build
import android.os.IBinder
import android.provider.Settings
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.WindowManager
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.sp
import kotlin.math.abs

/**
 * Foreground service that paints a draggable, translucent "Nexus dot" on top of other apps using the
 * SYSTEM_ALERT_WINDOW capability. Tapping the dot toggles a mini Compose chat bottom sheet; dragging
 * repositions it. The service is controlled by the app and by [QuickTileService].
 *
 * Deliberately lightweight: a single overlay view for the dot, a second overlay view (added only
 * while open) for the sheet, and no AccessibilityService — the dot never reads other apps' content.
 */
class FloatingDotService : Service() {

    private lateinit var windowManager: WindowManager

    private var dotHost: OverlayComposeHost? = null
    private var dotParams: WindowManager.LayoutParams? = null

    private var sheetHost: OverlayComposeHost? = null
    private var sheetOpen = false

    // Overlay-local chat state. Replaced by the shared transport during integration.
    private val messages = mutableStateListOf<OverlayMessage>()
    private var sending by mutableStateOf(false)
    private var nextId = 0L

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        windowManager = getSystemService(Context.WINDOW_SERVICE) as WindowManager
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                stopSelfCleanly()
                return START_NOT_STICKY
            }
            ACTION_TOGGLE -> {
                // Toggle acts as a hide/show for the whole dot when triggered from the tile.
                if (dotHost == null) ensureDot() else stopSelfCleanly()
                return START_STICKY
            }
            else -> Unit
        }

        startForegroundSafely()

        if (!Settings.canDrawOverlays(this)) {
            // No permission -> nothing to draw. Keep the notification so the user can grant and retry.
            return START_STICKY
        }
        ensureDot()
        return START_STICKY
    }

    // region Foreground notification -------------------------------------------------------------

    private fun startForegroundSafely() {
        val channelId = ensureChannel()
        val tapIntent = packageManager.getLaunchIntentForPackage(packageName)
        val contentPi = tapIntent?.let {
            PendingIntent.getActivity(
                this, 0, it,
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
            )
        }
        val stopPi = PendingIntent.getService(
            this, 1, Intent(this, FloatingDotService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )

        val notification: Notification = Notification.Builder(this, channelId)
            .setContentTitle("Nexus")
            .setContentText("Floating chat is active")
            .setSmallIcon(android.R.drawable.ic_menu_edit)
            .setOngoing(true)
            .apply { contentPi?.let { setContentIntent(it) } }
            .addAction(Notification.Action.Builder(null, "Hide", stopPi).build())
            .build()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun ensureChannel(): String {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val nm = getSystemService(NotificationManager::class.java)
            if (nm.getNotificationChannel(CHANNEL_ID) == null) {
                nm.createNotificationChannel(
                    NotificationChannel(CHANNEL_ID, "Nexus overlay", NotificationManager.IMPORTANCE_LOW).apply {
                        description = "Keeps the floating Nexus dot running."
                        setShowBadge(false)
                    },
                )
            }
        }
        return CHANNEL_ID
    }

    // endregion

    // region Dot ----------------------------------------------------------------------------------

    private fun ensureDot() {
        if (dotHost != null) return

        val params = WindowManager.LayoutParams(
            WindowManager.LayoutParams.WRAP_CONTENT,
            WindowManager.LayoutParams.WRAP_CONTENT,
            overlayType(),
            WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE or WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL,
            PixelFormat.TRANSLUCENT,
        ).apply {
            gravity = Gravity.TOP or Gravity.START
            x = 24
            y = 240
        }

        val host = OverlayComposeHost(this) {
            Box(
                modifier = Modifier
                    .size(OverlayTokens.dotSize)
                    .background(OverlayTokens.dotFill, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                Text("N", color = OverlayTokens.dotGlyph, fontSize = 22.sp)
            }
        }
        host.view.setOnTouchListener(DragTapListener(params))

        host.attach()
        windowManager.addView(host.view, params)
        dotHost = host
        dotParams = params
        isRunning = true
        QuickTileService.requestUpdate(this)
    }

    /** Handles repositioning the dot window on drag and treating a near-stationary release as a tap. */
    private inner class DragTapListener(private val params: WindowManager.LayoutParams) : View.OnTouchListener {
        private var downX = 0
        private var downY = 0
        private var touchRawX = 0f
        private var touchRawY = 0f

        override fun onTouch(v: View, event: MotionEvent): Boolean {
            when (event.action) {
                MotionEvent.ACTION_DOWN -> {
                    downX = params.x
                    downY = params.y
                    touchRawX = event.rawX
                    touchRawY = event.rawY
                    return true
                }
                MotionEvent.ACTION_MOVE -> {
                    params.x = downX + (event.rawX - touchRawX).toInt()
                    params.y = downY + (event.rawY - touchRawY).toInt()
                    dotHost?.view?.let { runCatching { windowManager.updateViewLayout(it, params) } }
                    return true
                }
                MotionEvent.ACTION_UP -> {
                    val moved = abs(event.rawX - touchRawX) + abs(event.rawY - touchRawY)
                    if (moved < TAP_SLOP_PX) {
                        v.performClick()
                        toggleSheet()
                    }
                    return true
                }
            }
            return false
        }
    }

    // endregion

    // region Chat sheet ---------------------------------------------------------------------------

    private fun toggleSheet() {
        if (sheetOpen) closeSheet() else openSheet()
    }

    private fun openSheet() {
        if (sheetOpen) return

        val params = WindowManager.LayoutParams(
            WindowManager.LayoutParams.MATCH_PARENT,
            WindowManager.LayoutParams.WRAP_CONTENT,
            overlayType(),
            // Focusable so the soft keyboard can target the composer; dim behind for focus.
            WindowManager.LayoutParams.FLAG_DIM_BEHIND,
            PixelFormat.TRANSLUCENT,
        ).apply {
            gravity = Gravity.BOTTOM
            dimAmount = 0.45f
            softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE
        }

        val host = OverlayComposeHost(this) {
            OverlayChatSheet(
                messages = messages,
                sending = sending,
                onSend = ::sendMessage,
                onClose = ::closeSheet,
            )
        }
        host.attach()
        windowManager.addView(host.view, params)
        sheetHost = host
        sheetOpen = true
    }

    private fun closeSheet() {
        val host = sheetHost ?: return
        runCatching { windowManager.removeView(host.view) }
        host.detach()
        sheetHost = null
        sheetOpen = false
    }

    private fun sendMessage(text: String) {
        messages.add(OverlayMessage(nextId++, text, fromUser = true))
        sending = true
        // Presentation-only acknowledgement. The metered BYOK / wholesale-key transport injected in
        // the integration phase replaces this with a real streamed reply.
        messages.add(
            OverlayMessage(
                nextId++,
                "Sending with your configured key…",
                fromUser = false,
            ),
        )
        sending = false
    }

    // endregion

    private fun overlayType(): Int =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
        } else {
            @Suppress("DEPRECATION")
            WindowManager.LayoutParams.TYPE_PHONE
        }

    private fun stopSelfCleanly() {
        closeSheet()
        dotHost?.let { host ->
            runCatching { windowManager.removeView(host.view) }
            host.detach()
        }
        dotHost = null
        dotParams = null
        isRunning = false
        QuickTileService.requestUpdate(this)
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onDestroy() {
        closeSheet()
        dotHost?.let { host ->
            runCatching { windowManager.removeView(host.view) }
            host.detach()
        }
        dotHost = null
        isRunning = false
        QuickTileService.requestUpdate(this)
        super.onDestroy()
    }

    companion object {
        const val ACTION_START = "com.nexus.overlay.action.START"
        const val ACTION_STOP = "com.nexus.overlay.action.STOP"
        const val ACTION_TOGGLE = "com.nexus.overlay.action.TOGGLE"

        /** Whether the dot overlay is currently shown. Read by [QuickTileService] to set tile state. */
        @Volatile
        var isRunning: Boolean = false
            private set

        private const val CHANNEL_ID = "nexus_overlay"
        private const val NOTIFICATION_ID = 0x4E58 // 'NX'
        private const val TAP_SLOP_PX = 16f

        /** Convenience launcher used by the app and the quick-settings tile. */
        fun start(context: Context) {
            val intent = Intent(context, FloatingDotService::class.java).setAction(ACTION_START)
            context.startForegroundService(intent)
        }

        fun stop(context: Context) {
            context.startService(Intent(context, FloatingDotService::class.java).setAction(ACTION_STOP))
        }
    }
}
