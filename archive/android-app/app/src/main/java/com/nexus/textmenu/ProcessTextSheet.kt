package com.nexus.textmenu

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.nexus.overlay.OverlayTokens

/** Lifecycle of the streamed answer shown in the sheet. */
private enum class StreamStatus { Streaming, Done, Failed }

/**
 * Bottom sheet shown by [ProcessTextActivity] over whatever app the user selected text in.
 *
 * It streams a reply for [selectedText] from the backend, renders it live, and — unless the host
 * marked the selection read-only — offers "Replace selected text", which hands the generated text
 * back through [onReplace]. [onDismiss] closes the sheet without changing the selection. A tap on the
 * dimmed scrim also dismisses.
 *
 * Pure dark-first Telegram styling via the shared [OverlayTokens]; no app theme is available here.
 */
@Composable
internal fun ProcessTextSheet(
    selectedText: String,
    readOnly: Boolean,
    onReplace: (String) -> Unit,
    onCopy: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val context = LocalContext.current
    val client = remember { ChatStreamClient(TextMenuConfig.load(context)) }

    var answer by remember { mutableStateOf("") }
    var status by remember { mutableStateOf(StreamStatus.Streaming) }
    var error by remember { mutableStateOf("") }
    // Bumping this key restarts the LaunchedEffect for "Regenerate".
    var attempt by remember { mutableIntStateOf(0) }

    LaunchedEffect(attempt) {
        answer = ""
        error = ""
        status = StreamStatus.Streaming
        client.stream(selectedText).collect { event ->
            when (event) {
                is ChatStreamEvent.Token -> answer += event.text
                is ChatStreamEvent.Completed -> status = StreamStatus.Done
                is ChatStreamEvent.Failed -> {
                    error = event.message
                    status = StreamStatus.Failed
                }
            }
        }
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(OverlayTokens.bg.copy(alpha = 0.55f))
            .clickable(
                onClick = onDismiss,
                indication = null,
                interactionSource = remember { androidx.compose.foundation.interaction.MutableInteractionSource() },
            ),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Surface(
            color = OverlayTokens.surface,
            shape = RoundedCornerShape(topStart = 16.dp, topEnd = 16.dp),
            modifier = Modifier
                .fillMaxWidth()
                // Swallow scrim clicks landing on the sheet itself.
                .clickable(
                    onClick = {},
                    indication = null,
                    interactionSource = remember { androidx.compose.foundation.interaction.MutableInteractionSource() },
                ),
        ) {
            Column(Modifier.fillMaxWidth()) {
                Grabber()
                Header(onClose = onDismiss)
                SelectionPreview(selectedText)
                AnswerArea(answer = answer, status = status, error = error)
                Actions(
                    status = status,
                    readOnly = readOnly,
                    hasAnswer = answer.isNotBlank(),
                    onReplace = { onReplace(answer.trim()) },
                    onCopy = { onCopy(answer.trim()) },
                    onRegenerate = { attempt++ },
                )
            }
        }
    }
}

@Composable
private fun Grabber() {
    Box(Modifier.fillMaxWidth().padding(top = 8.dp), contentAlignment = Alignment.Center) {
        Box(
            Modifier
                .size(width = 36.dp, height = 4.dp)
                .background(OverlayTokens.textSecondary.copy(alpha = 0.5f), RoundedCornerShape(2.dp)),
        )
    }
}

@Composable
private fun Header(onClose: () -> Unit) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        Box(
            Modifier
                .size(28.dp)
                .background(OverlayTokens.accent, RoundedCornerShape(8.dp)),
            contentAlignment = Alignment.Center,
        ) {
            Text("N", color = OverlayTokens.onAccent, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
        }
        Spacer(Modifier.size(10.dp))
        Column(Modifier.weight(1f)) {
            Text("Nexus", color = OverlayTokens.textPrimary, fontSize = 15.sp, fontWeight = FontWeight.SemiBold)
            Text("Acting on your selection", color = OverlayTokens.textSecondary, fontSize = 12.sp)
        }
        Box(
            Modifier
                .size(32.dp)
                .clickable(onClick = onClose),
            contentAlignment = Alignment.Center,
        ) {
            Text("✕", color = OverlayTokens.textSecondary, fontSize = 16.sp)
        }
    }
}

@Composable
private fun SelectionPreview(selectedText: String) {
    Surface(
        color = OverlayTokens.surfaceRaised,
        shape = RoundedCornerShape(12.dp),
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 16.dp),
    ) {
        Text(
            text = selectedText,
            color = OverlayTokens.textSecondary,
            fontSize = 13.sp,
            maxLines = 3,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
        )
    }
}

@Composable
private fun AnswerArea(answer: String, status: StreamStatus, error: String) {
    Box(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 96.dp, max = 320.dp)
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        when {
            status == StreamStatus.Failed -> {
                Text(
                    text = error.ifBlank { "Something went wrong." },
                    color = OverlayTokens.textSecondary,
                    fontSize = 14.sp,
                    modifier = Modifier.align(Alignment.TopStart),
                )
            }

            answer.isEmpty() && status == StreamStatus.Streaming -> {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    CircularProgressIndicator(
                        color = OverlayTokens.accent,
                        strokeWidth = 2.dp,
                        modifier = Modifier.size(16.dp),
                    )
                    Spacer(Modifier.size(10.dp))
                    Text("Thinking…", color = OverlayTokens.textSecondary, fontSize = 14.sp)
                }
            }

            else -> {
                Text(
                    text = answer + if (status == StreamStatus.Streaming) " ▋" else "",
                    color = OverlayTokens.textPrimary,
                    fontSize = 15.sp,
                    modifier = Modifier
                        .fillMaxWidth()
                        .verticalScroll(rememberScrollState()),
                )
            }
        }
    }
}

@Composable
private fun Actions(
    status: StreamStatus,
    readOnly: Boolean,
    hasAnswer: Boolean,
    onReplace: () -> Unit,
    onCopy: () -> Unit,
    onRegenerate: () -> Unit,
) {
    val streaming = status == StreamStatus.Streaming
    val canUseResult = hasAnswer && !streaming

    Row(
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .padding(16.dp),
    ) {
        if (status == StreamStatus.Failed) {
            PillButton(
                label = "Try again",
                filled = true,
                enabled = true,
                onClick = onRegenerate,
                modifier = Modifier.weight(1f),
            )
            return@Row
        }

        PillButton(
            label = "Copy",
            filled = false,
            enabled = canUseResult,
            onClick = onCopy,
            modifier = Modifier.weight(1f),
        )
        PillButton(
            label = "Regenerate",
            filled = false,
            enabled = !streaming,
            onClick = onRegenerate,
            modifier = Modifier.weight(1f),
        )
        if (!readOnly) {
            PillButton(
                label = "Replace",
                filled = true,
                enabled = canUseResult,
                onClick = onReplace,
                modifier = Modifier.weight(1.2f),
            )
        }
    }
}

@Composable
private fun PillButton(
    label: String,
    filled: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val container = when {
        !enabled -> OverlayTokens.surfaceRaised
        filled -> OverlayTokens.accent
        else -> OverlayTokens.surfaceRaised
    }
    val content = when {
        !enabled -> OverlayTokens.textSecondary
        filled -> OverlayTokens.onAccent
        else -> OverlayTokens.textPrimary
    }
    Surface(
        color = container,
        shape = RoundedCornerShape(18.dp),
        modifier = modifier
            .heightIn(min = 44.dp)
            .clickable(enabled = enabled, onClick = onClick),
    ) {
        Box(contentAlignment = Alignment.Center, modifier = Modifier.fillMaxWidth().padding(vertical = 12.dp)) {
            Text(label, color = content, fontSize = 14.sp, fontWeight = FontWeight.Medium)
        }
    }
}
