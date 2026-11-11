package com.nexus.overlay

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextField
import androidx.compose.material3.TextFieldDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/** One rendered chat line. Kept overlay-local; wire to the shared transport in the integration phase. */
internal data class OverlayMessage(
    val id: Long,
    val text: String,
    val fromUser: Boolean,
)

/**
 * The mini Compose chat surface shown as a bottom sheet from the floating dot.
 *
 * Pure UI: it renders [messages] and reports composed text via [onSend] and a close request via
 * [onClose]. No networking here — the overlay owns presentation only; the metered BYOK/API-key
 * transport lives behind the shared contracts and is injected by the host.
 */
@Composable
internal fun OverlayChatSheet(
    messages: List<OverlayMessage>,
    sending: Boolean,
    onSend: (String) -> Unit,
    onClose: () -> Unit,
) {
    Surface(
        color = OverlayTokens.surface,
        shape = RoundedCornerShape(topStart = OverlayTokens.sheetCorner, topEnd = OverlayTokens.sheetCorner),
        tonalElevation = 0.dp,
        modifier = Modifier
            .fillMaxWidth()
            .height(OverlayTokens.sheetHeight),
    ) {
        Column(Modifier.fillMaxWidth()) {
            Header(onClose = onClose)
            MessageList(messages = messages, modifier = Modifier.weight(1f))
            Composer(sending = sending, onSend = onSend)
        }
    }
}

@Composable
private fun Header(onClose: () -> Unit) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .background(OverlayTokens.surfaceRaised)
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        Box(
            Modifier
                .size(28.dp)
                .background(OverlayTokens.accent, RoundedCornerShape(8.dp)),
            contentAlignment = Alignment.Center,
        ) {
            Text("N", color = OverlayTokens.onAccent, fontSize = 15.sp)
        }
        Spacer(Modifier.size(10.dp))
        Column(Modifier.weight(1f)) {
            Text("Nexus", color = OverlayTokens.textPrimary, fontSize = 15.sp)
            Text("Quick chat", color = OverlayTokens.textSecondary, fontSize = 12.sp)
        }
        IconButton(onClick = onClose) {
            Text("✕", color = OverlayTokens.textSecondary, fontSize = 16.sp)
        }
    }
}

@Composable
private fun MessageList(messages: List<OverlayMessage>, modifier: Modifier = Modifier) {
    val listState = rememberLazyListState()
    LaunchedEffect(messages.size) {
        if (messages.isNotEmpty()) listState.animateScrollToItem(messages.lastIndex)
    }
    Box(modifier.background(OverlayTokens.bg)) {
        if (messages.isEmpty()) {
            Text(
                text = "Ask anything. Your keys, your usage.",
                color = OverlayTokens.textSecondary,
                fontSize = 13.sp,
                modifier = Modifier.align(Alignment.Center).padding(24.dp),
            )
        }
        LazyColumn(
            state = listState,
            modifier = Modifier.fillMaxWidth(),
            contentPadding = androidx.compose.foundation.layout.PaddingValues(12.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            items(messages, key = { it.id }) { msg -> MessageBubble(msg) }
        }
    }
}

@Composable
private fun MessageBubble(msg: OverlayMessage) {
    val alignment = if (msg.fromUser) Alignment.CenterEnd else Alignment.CenterStart
    val bubble = if (msg.fromUser) OverlayTokens.bubbleOut else OverlayTokens.bubbleIn
    val shape = if (msg.fromUser) {
        RoundedCornerShape(OverlayTokens.bubbleCorner, OverlayTokens.bubbleCorner, 4.dp, OverlayTokens.bubbleCorner)
    } else {
        RoundedCornerShape(OverlayTokens.bubbleCorner, OverlayTokens.bubbleCorner, OverlayTokens.bubbleCorner, 4.dp)
    }
    Box(Modifier.fillMaxWidth(), contentAlignment = alignment) {
        Surface(color = bubble, shape = shape, modifier = Modifier.widthIn(max = 260.dp)) {
            Text(
                text = msg.text,
                color = OverlayTokens.textOnBubble,
                fontSize = 14.sp,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
            )
        }
    }
}

@Composable
private fun Composer(sending: Boolean, onSend: (String) -> Unit) {
    var draft by remember { mutableStateOf("") }
    val submit = {
        val trimmed = draft.trim()
        if (trimmed.isNotEmpty() && !sending) {
            onSend(trimmed)
            draft = ""
        }
    }
    Row(
        verticalAlignment = Alignment.Bottom,
        modifier = Modifier
            .fillMaxWidth()
            .background(OverlayTokens.surfaceRaised)
            .padding(horizontal = 8.dp, vertical = 8.dp),
    ) {
        TextField(
            value = draft,
            onValueChange = { draft = it },
            placeholder = { Text("Message", color = OverlayTokens.textSecondary, fontSize = 14.sp) },
            singleLine = false,
            maxLines = 4,
            textStyle = MaterialTheme.typography.bodyMedium.copy(
                color = OverlayTokens.textPrimary,
                fontSize = 14.sp,
            ),
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
            keyboardActions = KeyboardActions(onSend = { submit() }),
            colors = TextFieldDefaults.colors(
                focusedContainerColor = OverlayTokens.bg,
                unfocusedContainerColor = OverlayTokens.bg,
                disabledContainerColor = OverlayTokens.bg,
                focusedIndicatorColor = androidx.compose.ui.graphics.Color.Transparent,
                unfocusedIndicatorColor = androidx.compose.ui.graphics.Color.Transparent,
                cursorColor = OverlayTokens.accent,
            ),
            shape = RoundedCornerShape(18.dp),
            modifier = Modifier
                .weight(1f)
                .heightIn(min = 44.dp, max = 120.dp),
        )
        Spacer(Modifier.size(6.dp))
        IconButton(
            onClick = submit,
            enabled = draft.isNotBlank() && !sending,
            modifier = Modifier.size(44.dp),
        ) {
            Icon(
                imageVector = Icons.AutoMirrored.Filled.Send,
                contentDescription = "Send",
                tint = if (draft.isNotBlank() && !sending) OverlayTokens.accent else OverlayTokens.textSecondary,
            )
        }
    }
}
