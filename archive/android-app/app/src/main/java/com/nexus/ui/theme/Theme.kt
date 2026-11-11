package com.nexus.ui.theme

import android.app.Activity
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.dp
import androidx.core.view.WindowCompat

// Radii mirror tokens.css: --r-sm 6 · --r-md 10 · --r-lg 16.
private val NexusShapes = Shapes(
    extraSmall = androidx.compose.foundation.shape.RoundedCornerShape(6.dp),
    small = androidx.compose.foundation.shape.RoundedCornerShape(6.dp),
    medium = androidx.compose.foundation.shape.RoundedCornerShape(10.dp),
    large = androidx.compose.foundation.shape.RoundedCornerShape(16.dp),
    extraLarge = androidx.compose.foundation.shape.RoundedCornerShape(16.dp),
)

private val DarkColors = darkColorScheme(
    primary = NexusAccent,
    onPrimary = NexusText,
    secondary = NexusAccentHover,
    onSecondary = NexusText,
    background = NexusBg,
    onBackground = NexusText,
    surface = NexusBgElev,
    onSurface = NexusText,
    surfaceVariant = NexusBgInput,
    onSurfaceVariant = NexusTextDim,
    outline = NexusBorder,
    error = NexusErr,
    onError = NexusText,
)

private val LightColors = lightColorScheme(
    primary = NexusAccent,
    onPrimary = NexusText,
    secondary = NexusAccentHover,
    onSecondary = NexusText,
    background = NexusBgLight,
    onBackground = NexusTextLight,
    surface = NexusBgElevLight,
    onSurface = NexusTextLight,
    surfaceVariant = NexusBgInputLight,
    onSurfaceVariant = NexusTextDimLight,
    outline = NexusBorderLight,
    error = NexusErr,
    onError = NexusText,
)

/**
 * Nexus app theme. Dark-first: we default to the dark Telegram-style palette and
 * only fall back to light when the caller explicitly asks for it, matching the
 * web panel's default. Pass [darkTheme] = false to opt a surface into light.
 */
@Composable
fun NexusTheme(
    darkTheme: Boolean = DEFAULT_DARK,
    content: @Composable () -> Unit,
) {
    val colors = if (darkTheme) DarkColors else LightColors

    val view = LocalView.current
    if (!view.isInEditMode) {
        SideEffect {
            val window = (view.context as Activity).window
            val barColor = colors.background.toArgb()
            window.statusBarColor = barColor
            window.navigationBarColor = barColor
            val controller = WindowCompat.getInsetsController(window, view)
            val lightBars = colors === LightColors
            controller.isAppearanceLightStatusBars = lightBars
            controller.isAppearanceLightNavigationBars = lightBars
        }
    }

    MaterialTheme(
        colorScheme = colors,
        typography = NexusTypography,
        shapes = NexusShapes,
        content = content,
    )
}

// Dark-first switch. Flip to false to let the system theme decide freely.
private const val DEFAULT_DARK = true
