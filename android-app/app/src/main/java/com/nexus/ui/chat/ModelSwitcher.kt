package com.nexus.ui.chat

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.ExpandMore
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

/**
 * A compact, tappable pill that shows the active model and opens a dropdown to switch.
 *
 * Lives in the chat top bar. Colors come from the ambient [MaterialTheme] (the host wraps the screen
 * in `com.nexus.ui.theme.NexusTheme`, a dark-first Telegram palette), so the switcher reads as part
 * of the same product in light and dark without hardcoding values.
 */
@Composable
internal fun ModelSwitcher(
    selectedModelId: String,
    models: List<AiModel>,
    onSelect: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    var expanded by remember { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme

    // Ensure the current model is always listed, even when it is a custom id not in the defaults.
    val options = remember(models, selectedModelId) {
        if (models.any { it.id == selectedModelId }) {
            models
        } else {
            models + AiModel(selectedModelId, AiModels.labelFor(selectedModelId), "Custom")
        }
    }

    Surface(
        color = colors.surfaceVariant,
        shape = RoundedCornerShape(16.dp),
        modifier = modifier.semantics {
            contentDescription = "Model: ${AiModels.labelFor(selectedModelId)}. Tap to change."
        },
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier
                .padding(horizontal = 12.dp, vertical = 6.dp),
        ) {
            Text(
                text = AiModels.labelFor(selectedModelId),
                color = colors.onSurfaceVariant,
                style = MaterialTheme.typography.labelLarge,
                fontWeight = FontWeight.Medium,
                modifier = Modifier
                    .clickableNoRipple { expanded = true },
            )
            Spacer(Modifier.width(4.dp))
            Icon(
                imageVector = Icons.Filled.ExpandMore,
                contentDescription = null,
                tint = colors.onSurfaceVariant,
                modifier = Modifier
                    .size(18.dp)
                    .clickableNoRipple { expanded = true },
            )
        }
    }

    DropdownMenu(
        expanded = expanded,
        onDismissRequest = { expanded = false },
    ) {
        options.forEach { model ->
            val selected = model.id == selectedModelId
            DropdownMenuItem(
                onClick = {
                    expanded = false
                    if (!selected) onSelect(model.id)
                },
                leadingIcon = {
                    Icon(
                        imageVector = Icons.Filled.Check,
                        contentDescription = null,
                        tint = colors.primary,
                        modifier = Modifier
                            .size(18.dp)
                            .alpha(if (selected) 1f else 0f),
                    )
                },
                text = {
                    Column {
                        Text(
                            text = model.label,
                            style = MaterialTheme.typography.bodyLarge,
                            color = colors.onSurface,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                        )
                        Text(
                            text = model.hint,
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.onSurfaceVariant,
                        )
                    }
                },
            )
        }
    }
}

/** Tap handling without the Material ripple, for inline text/icon triggers in a dense bar. */
private fun Modifier.clickableNoRipple(onClick: () -> Unit): Modifier = this.then(
    androidx.compose.foundation.clickable(
        interactionSource = androidx.compose.foundation.interaction.MutableInteractionSource(),
        indication = null,
        onClick = onClick,
    ),
)
