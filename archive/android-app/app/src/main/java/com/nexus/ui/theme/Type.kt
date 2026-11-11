package com.nexus.ui.theme

import androidx.compose.material3.Typography
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.unit.sp

// Type scale mirrors DESIGN-SYSTEM.md (1.25 ratio):
//   xs 12 · sm 14 · md 16 · lg 20 · xl 25 · 2xl 31
// Weights 400 / 500 / 600; line-heights tight 1.2, normal 1.5.
// FontFamily.Default resolves to the platform system stack (Roboto on Android),
// matching the web `-apple-system, "Segoe UI", Roboto, …` intent.

private val family = FontFamily.Default

private val lh = LineHeightStyle(
    alignment = LineHeightStyle.Alignment.Center,
    trim = LineHeightStyle.Trim.None,
)

val NexusTypography = Typography(
    // --fs-2xl 31 — screen titles
    headlineLarge = TextStyle(
        fontFamily = family, fontWeight = FontWeight.SemiBold,
        fontSize = 31.sp, lineHeight = 37.sp, lineHeightStyle = lh,
    ),
    // --fs-xl 25 — section headers
    headlineMedium = TextStyle(
        fontFamily = family, fontWeight = FontWeight.SemiBold,
        fontSize = 25.sp, lineHeight = 30.sp, lineHeightStyle = lh,
    ),
    // --fs-lg 20 — card/list headers
    titleLarge = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Medium,
        fontSize = 20.sp, lineHeight = 24.sp, lineHeightStyle = lh,
    ),
    titleMedium = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Medium,
        fontSize = 16.sp, lineHeight = 20.sp, lineHeightStyle = lh,
    ),
    // --fs-md 16 — body / message text (1.5 line-height)
    bodyLarge = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Normal,
        fontSize = 16.sp, lineHeight = 24.sp, lineHeightStyle = lh,
    ),
    // --fs-sm 14 — secondary text
    bodyMedium = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Normal,
        fontSize = 14.sp, lineHeight = 21.sp, lineHeightStyle = lh,
    ),
    // --fs-xs 12 — timestamps, captions
    bodySmall = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Normal,
        fontSize = 12.sp, lineHeight = 16.sp, lineHeightStyle = lh,
    ),
    labelLarge = TextStyle(
        fontFamily = family, fontWeight = FontWeight.Medium,
        fontSize = 14.sp, lineHeight = 18.sp, lineHeightStyle = lh,
    ),
)
