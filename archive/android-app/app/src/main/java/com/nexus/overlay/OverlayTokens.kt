package com.nexus.overlay

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

/**
 * Overlay-local mirror of the Nexus design tokens (web-panel/src/lib/styles/tokens.css).
 *
 * The overlay runs in a Window that is not themed by the host app, so it cannot inherit the shared
 * MaterialTheme. These constants reproduce the dark-first, Telegram-style palette so the floating
 * dot and chat sheet read as the same product as the rest of Nexus.
 */
internal object OverlayTokens {
    // Surfaces
    val bg = Color(0xFF17212B)          // --color-bg: chat background
    val surface = Color(0xFF1D2733)     // --color-surface: sheet background
    val surfaceRaised = Color(0xFF232E3C) // --color-surface-raised: header / input row
    val divider = Color(0x14FFFFFF)     // 8% white hairline

    // Brand / accent
    val accent = Color(0xFF3390EC)      // --color-accent: Telegram blue
    val accentPressed = Color(0xFF2B7CD3)
    val onAccent = Color(0xFFFFFFFF)

    // Message bubbles
    val bubbleIn = Color(0xFF182533)    // incoming (assistant)
    val bubbleOut = Color(0xFF2B5278)   // outgoing (user)

    // Text
    val textPrimary = Color(0xFFFFFFFF)
    val textSecondary = Color(0xFF8696A4) // --color-text-muted
    val textOnBubble = Color(0xFFFFFFFF)

    // Floating dot
    val dotFill = Color(0xE63390EC)     // translucent accent (90% alpha)
    val dotGlyph = Color(0xFFFFFFFF)

    // Geometry
    val dotSize = 56.dp
    val sheetCorner = 16.dp
    val bubbleCorner = 14.dp
    val sheetHeight = 420.dp
}
