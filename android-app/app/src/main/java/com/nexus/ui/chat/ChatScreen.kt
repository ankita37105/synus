package com.nexus.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.Send
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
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
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Stateful entry point: observes [ChatViewModel] and renders [ChatScreen]. The nav host builds the
 * view model via [ChatViewModel.Factory] (supplying the Room repository and HTTP sender) and passes
 * [onBack]. Wrap the whole screen in `com.nexus.ui.theme.NexusTheme` at the nav root so the dark,
 * Telegram-style palette is ambient here.
 */
@Composable
internal fun ChatRoute(
    viewModel: ChatViewModel,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    ChatScreen(
        state = state,
        onBack = onBack,
        onSend = viewModel::send,
        onSelectModel = viewModel::selectModel,
        onRetry = { viewModel.send(it) },
        onDismissError = viewModel::dismissError,
        modifier = modifier,
    )
}

/**
 * Pure, state-driven conversation screen: top bar with back + title + [ModelSwitcher], a scrolling
 * list of message bubbles, an optional error banner, and the composer. No side effects beyond the
 * callbacks, so it is straightforward to preview and test.
 */
@Composable
internal fun ChatScreen(
    state: ChatUiState,
    onBack: () -> Unit,
    onSend: (String) -> Unit,
    onSelectModel: (String) -> Unit,
    onRetry: (String) -> Unit,
    onDismissError: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    Column(
        modifier = modifier
            .fillMaxSize()
            .background(colors.background)
            .statusBarsPadding(),
    ) {
        ChatTopBar(
            title = state.title,
            selectedModelId = state.selectedModelId,
            models = state.models,
            onBack = onBack,
            onSelectModel = onSelectModel,
        )

        AnimatedVisibility(visible = state.errorBanner != null) {
            ErrorBanner(message = state.errorBanner.orEmpty(), onDismiss = onDismissError)
        }

        MessageList(
            messages = state.messages,
            onRetry = onRetry,
            modifier = Modifier.weight(1f),
        )

        Composer(
            enabled = state.composerEnabled,
            onSend = onSend,
            modifier = Modifier
                .navigationBarsPadding()
                .imePadding(),
        )
    }
}

@Composable
private fun ChatTopBar(
    title: String,
    selectedModelId: String,
    models: List<AiModel>,
    onBack: () -> Unit,
    onSelectModel: (String) -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surface)
            .padding(horizontal = 4.dp, vertical = 8.dp),
    ) {
        IconButton(onClick = onBack) {
            Icon(
                imageVector = Icons.AutoMirrored.Filled.ArrowBack,
                contentDescription = "Back",
                tint = colors.onSurface,
            )
        }
        Text(
            text = title.ifBlank { "Chat" },
            style = MaterialTheme.typography.titleMedium,
            color = colors.onSurface,
            maxLines = 1,
            modifier = Modifier
                .weight(1f)
                .padding(horizontal = 4.dp),
        )
        ModelSwitcher(
            selectedModelId = selectedModelId,
            models = models,
            onSelect = onSelectModel,
            modifier = Modifier.padding(end = 12.dp),
        )
    }
}

@Composable
private fun ErrorBanner(message: String, onDismiss: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.errorContainer)
            .padding(start = 16.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
    ) {
        Text(
            text = message,
            style = MaterialTheme.typography.bodySmall,
            color = colors.onErrorContainer,
            modifier = Modifier.weight(1f),
        )
        TextButton(onClick = onDismiss) {
            Text("Dismiss", color = colors.onErrorContainer)
        }
    }
}

@Composable
private fun MessageList(
    messages: List<ChatMessage>,
    onRetry: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    val listState = rememberLazyListState()
    LaunchedEffect(messages.size, messages.lastOrNull()?.text) {
        if (messages.isNotEmpty()) listState.animateScrollToItem(messages.lastIndex)
    }
    Box(modifier.fillMaxSize().background(colors.background)) {
        if (messages.isEmpty()) {
            EmptyState(modifier = Modifier.align(Alignment.Center))
        }
        LazyColumn(
            state = listState,
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(horizontal = 12.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            items(messages, key = { it.id }) { message ->
                MessageRow(message = message, onRetry = onRetry)
            }
        }
    }
}

@Composable
private fun EmptyState(modifier: Modifier = Modifier) {
    val colors = MaterialTheme.colorScheme
    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        modifier = modifier.padding(32.dp),
    ) {
        Text(
            text = "Start the conversation",
            style = MaterialTheme.typography.titleSmall,
            color = colors.onSurface,
        )
        Spacer(Modifier.size(6.dp))
        Text(
            text = "Ask anything. Your keys, your usage.",
            style = MaterialTheme.typography.bodySmall,
            color = colors.onSurfaceVariant,
        )
    }
}

@Composable
private fun MessageRow(message: ChatMessage, onRetry: (String) -> Unit) {
    val colors = MaterialTheme.colorScheme
    val alignment = if (message.isUser) Alignment.CenterEnd else Alignment.CenterStart
    val bubbleColor = if (message.isUser) colors.primaryContainer else colors.surfaceVariant
    val textColor = if (message.isUser) colors.onPrimaryContainer else colors.onSurfaceVariant
    val shape = if (message.isUser) {
        RoundedCornerShape(14.dp, 14.dp, 4.dp, 14.dp)
    } else {
        RoundedCornerShape(14.dp, 14.dp, 14.dp, 4.dp)
    }

    Box(Modifier.fillMaxWidth(), contentAlignment = alignment) {
        Column(horizontalAlignment = if (message.isUser) Alignment.End else Alignment.Start) {
            Surface(color = bubbleColor, shape = shape, modifier = Modifier.widthIn(max = 300.dp)) {
                Column(Modifier.padding(horizontal = 12.dp, vertical = 8.dp)) {
                    if (message.text.isNotEmpty()) {
                        Text(
                            text = message.text,
                            style = MaterialTheme.typography.bodyMedium,
                            color = textColor,
                        )
                    }
                    if (message.status == MessageStatus.Streaming && message.text.isEmpty()) {
                        TypingIndicator(tint = textColor)
                    }
                }
            }
            MessageMeta(message = message, onRetry = onRetry)
        }
    }
}

@Composable
private fun MessageMeta(message: ChatMessage, onRetry: (String) -> Unit) {
    val colors = MaterialTheme.colorScheme
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier.padding(horizontal = 6.dp, vertical = 2.dp),
    ) {
        when (message.status) {
            MessageStatus.Failed -> {
                Text(
                    text = "Failed",
                    style = MaterialTheme.typography.labelSmall,
                    color = colors.error,
                )
                if (message.isUser) {
                    Spacer(Modifier.size(6.dp))
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        modifier = Modifier.heightIn(min = 20.dp),
                    ) {
                        IconButton(
                            onClick = { onRetry(message.text) },
                            modifier = Modifier.size(20.dp),
                        ) {
                            Icon(
                                imageVector = Icons.Filled.Refresh,
                                contentDescription = "Retry",
                                tint = colors.primary,
                                modifier = Modifier.size(16.dp),
                            )
                        }
                    }
                }
            }

            MessageStatus.Sending -> Text(
                text = "Sending…",
                style = MaterialTheme.typography.labelSmall,
                color = colors.onSurfaceVariant,
            )

            else -> Text(
                text = message.timeLabel,
                style = MaterialTheme.typography.labelSmall,
                color = colors.onSurfaceVariant,
            )
        }
    }
}

@Composable
private fun TypingIndicator(tint: Color) {
    CircularProgressIndicator(
        color = tint,
        strokeWidth = 2.dp,
        modifier = Modifier.size(16.dp),
    )
}

@Composable
private fun Composer(
    enabled: Boolean,
    onSend: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    var draft by remember { mutableStateOf("") }
    val submit = {
        val trimmed = draft.trim()
        if (trimmed.isNotEmpty() && enabled) {
            onSend(trimmed)
            draft = ""
        }
    }
    Row(
        verticalAlignment = Alignment.Bottom,
        modifier = modifier
            .fillMaxWidth()
            .background(colors.surface)
            .padding(horizontal = 8.dp, vertical = 8.dp),
    ) {
        TextField(
            value = draft,
            onValueChange = { draft = it },
            enabled = enabled,
            placeholder = {
                Text(
                    text = if (enabled) "Message" else "Waiting for reply…",
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.onSurfaceVariant,
                )
            },
            singleLine = false,
            maxLines = 5,
            textStyle = MaterialTheme.typography.bodyMedium.copy(color = colors.onSurface),
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
            keyboardActions = KeyboardActions(onSend = { submit() }),
            colors = TextFieldDefaults.colors(
                focusedContainerColor = colors.background,
                unfocusedContainerColor = colors.background,
                disabledContainerColor = colors.background,
                focusedIndicatorColor = Color.Transparent,
                unfocusedIndicatorColor = Color.Transparent,
                disabledIndicatorColor = Color.Transparent,
                cursorColor = colors.primary,
            ),
            shape = RoundedCornerShape(18.dp),
            modifier = Modifier
                .weight(1f)
                .heightIn(min = 44.dp, max = 140.dp),
        )
        Spacer(Modifier.size(6.dp))
        val canSend = draft.isNotBlank() && enabled
        IconButton(
            onClick = submit,
            enabled = canSend,
            modifier = Modifier.size(44.dp),
        ) {
            Icon(
                imageVector = Icons.AutoMirrored.Filled.Send,
                contentDescription = "Send",
                tint = if (canSend) colors.primary else colors.onSurfaceVariant,
            )
        }
    }
}
