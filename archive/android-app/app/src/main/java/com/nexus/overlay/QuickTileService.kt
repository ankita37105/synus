package com.nexus.overlay

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService

/**
 * Quick-settings tile that toggles the [FloatingDotService] floating dot on and off.
 *
 * When the overlay permission is missing the tile defers to the system settings screen so the user
 * can grant SYSTEM_ALERT_WINDOW, then flips the dot on. The tile mirrors [FloatingDotService.isRunning]
 * so its active/inactive state stays in sync whether toggled from here or from the app.
 */
class QuickTileService : TileService() {

    override fun onStartListening() {
        super.onStartListening()
        syncTile()
    }

    override fun onClick() {
        super.onClick()

        if (!Settings.canDrawOverlays(this)) {
            // Can't draw the overlay yet — send the user to grant the permission, then collapse.
            val intent = Intent(
                Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                Uri.parse("package:$packageName"),
            ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            startActivityAndCollapse(
                android.app.PendingIntent.getActivity(
                    this, 0, intent,
                    android.app.PendingIntent.FLAG_IMMUTABLE or android.app.PendingIntent.FLAG_UPDATE_CURRENT,
                ),
            )
            return
        }

        if (FloatingDotService.isRunning) {
            FloatingDotService.stop(this)
        } else {
            FloatingDotService.start(this)
        }
        syncTile()
    }

    private fun syncTile() {
        val tile = qsTile ?: return
        val active = FloatingDotService.isRunning
        tile.state = if (active) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        tile.label = "Nexus dot"
        tile.contentDescription = if (active) "Hide Nexus floating dot" else "Show Nexus floating dot"
        tile.updateTile()
    }

    companion object {
        /** Ask the platform to re-poll this tile so [syncTile] runs with the latest service state. */
        fun requestUpdate(context: Context) {
            runCatching {
                requestListeningState(context, ComponentName(context, QuickTileService::class.java))
            }
        }
    }
}
