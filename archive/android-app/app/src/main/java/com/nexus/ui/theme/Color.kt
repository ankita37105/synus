package com.nexus.ui.theme

import androidx.compose.ui.graphics.Color

// Dark-first palette — 1:1 with web-panel/src/lib/styles/tokens.css.
// This file is the single source of truth for color in Compose UI.

val NexusBg = Color(0xFF0E1621)        // --bg          app background
val NexusBgElev = Color(0xFF17212B)    // --bg-elev     panels, sidebar
val NexusBgInput = Color(0xFF242F3D)   // --bg-input    inputs, incoming bubbles
val NexusAccent = Color(0xFF2EA6FF)    // --accent      primary, links, outgoing
val NexusAccentHover = Color(0xFF54B6FF) // --accent-hover
val NexusText = Color(0xFFFFFFFF)      // --text        primary text
val NexusTextDim = Color(0xFF8698A8)   // --text-dim    secondary, timestamps
val NexusBorder = Color(0xFF101921)    // --border      separators
val NexusOk = Color(0xFF4DCB5F)        // --ok          success
val NexusWarn = Color(0xFFE8B23A)      // --warn        warning
val NexusErr = Color(0xFFE5484D)       // --err         error / destructive

// Light theme overrides (--data-theme="light"); shipped later, parked here so
// the Compose theme can switch without touching call sites.
val NexusBgLight = Color(0xFFFFFFFF)
val NexusBgElevLight = Color(0xFFF1F4F6)
val NexusBgInputLight = Color(0xFFE7ECF0)
val NexusTextLight = Color(0xFF0E1621)
val NexusTextDimLight = Color(0xFF5A6B7A)
val NexusBorderLight = Color(0xFFD4DCE2)
