package com.nexus.ui.threads

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Chat
import androidx.compose.material.icons.filled.Add
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Badge
import androidx.compose.material3.ExtendedFloatingActionButton
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle

/**
 * Stateful entry point for the home screen. Observes [ThreadsViewModel], navigates on open/create.
 * Wrap at the nav root in `com.nexus.ui.theme.NexusTheme` for the dark, Telegram-style palette.
 */
@Composable
internal fun ThreadListRoute(
    viewModel: ThreadsViewModel,
    onOpenThread: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by viewModel.uiState.collectAsStateWithLifecycle()
    ThreadListScreen(
        state = state,
        onOpenThread = { viewModel.openThread(it, onOpenThread) },
        onNewChat = { viewModel.createThread(onOpenThread) },
        onDeleteThread = viewModel::deleteThread,
        onDismissError = viewModel::dismissError,
        modifier = modifier,
    )
}

/**
 * Pure, state-driven roster of conversations with a "New chat" FAB. Tapping a row opens it;
 * long-pressing offers delete via a confirmation dialog so a conversation is never lost by accident.
 */
@Composable
internal fun ThreadListScreen(
    state: ThreadsUiState,
    onOpenThread: (String) -> Unit,
    onNewChat: () -> Unit,
    onDeleteThread: (String) -> Unit,
    onDismissError: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = MaterialTheme.colorScheme
    var pendingDelete by remember { mutableStateOf<ThreadSummary?>(null) }

    Box(
        modifier = modifier
            .fillMaxSize()
            .background(colors.background)
            .statusBarsPadding(),
    ) {
        Column(Modifier.fillMaxSize()) {
            Header()

            AnimatedVisibility(visible = state.errorBanner != null) {
                ErrorBanner(message = state.errorBanner.orEmpty(), onDismiss = onDismissError)
            }

            when {
                state.isEmpty -> EmptyState(onNewChat = onNewChat, modifier = Modifier.weight(1f))
                else -> ThreadList(
                    threads = state.threads,
                    onOpenThread = onOpenThread,
                    onRequestDelete = { pendingDelete = it },
                    modifier = Modifier.weight(1f),
                )
            }
        }

        ExtendedFloatingActionButton(
            onClick = onNewChat,
            icon = { Icon(Icons.Filled.Add, contentDescription = null) },
            text = { Text("New chat") },
            containerColor = colors.primary,
            contentColor = colors.onPrimary,
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .navigationBarsPadding()
                .padding(16.dp),
        )
    }

    pendingDelete?.let { target ->
        DeleteDialog(
            thread = target,
            onConfirm = {
                onDeleteThread(target.id)
                pendingDelete = null
            },
            onDismiss = { pendingDelete = null },
        )
    }
}

@Composable
private fun Header() {
    val colors = MaterialTheme.colorScheme
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surface)
            .padding(horizontal = 16.dp, vertical = 14.dp),
    ) {
        Text(
            text = "Nexus",
            style = MaterialTheme.typography.titleLarge,
            fontWeight = FontWeight.SemiBold,
            color = colors.onSurface,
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
private fun ThreadList(
    threads: List<ThreadSummary>,
    onOpenThread: (String) -> Unit,
    onRequestDelete: (ThreadSummary) -> Unit,
    modifier: Modifier = Modifier,
) {
    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(bottom = 96.dp),
    ) {
        items(threads, key = { it.id }) { thread ->
            ThreadRow(
                thread = thread,
                onOpen = { onOpenThread(thread.id) },
                onLongPress = { onRequestDelete(thread) },
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun ThreadRow(
    thread: ThreadSummary,
    onOpen: () -> Unit,
    onLongPress: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    Row(
        verticalAlignment = Alignment.CenterVertically,
        modifier = Modifier
            .fillMaxWidth()
            .combinedClickable(onClick = onOpen, onLongClick = onLongPress)
            .padding(horizontal = 16.dp, vertical = 12.dp),
    ) {
        Avatar(title = thread.title)
        Spacer(Modifier.width(12.dp))
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = thread.title.ifBlank { "New chat" },
                    style = MaterialTheme.typography.titleSmall,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                Spacer(Modifier.width(8.dp))
                Text(
                    text = thread.timeLabel,
                    style = MaterialTheme.typography.labelSmall,
                    color = colors.onSurfaceVariant,
                )
            }
            Spacer(Modifier.size(2.dp))
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = thread.lastMessagePreview.ifBlank { "No messages yet" },
                    style = MaterialTheme.typography.bodyMedium,
                    color = colors.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (thread.hasUnread) {
                    Spacer(Modifier.width(8.dp))
                    Badge(
                        containerColor = colors.primary,
                        contentColor = colors.onPrimary,
                    ) {
                        Text(if (thread.unreadCount > 99) "99+" else thread.unreadCount.toString())
                    }
                }
            }
        }
    }
}

@Composable
private fun Avatar(title: String) {
    val colors = MaterialTheme.colorScheme
    val initial = title.trim().firstOrNull()?.uppercaseChar()?.toString() ?: "N"
    Surface(
        color = colors.primaryContainer,
        shape = CircleShape,
        modifier = Modifier.size(44.dp),
    ) {
        Box(contentAlignment = Alignment.Center) {
            Text(
                text = initial,
                style = MaterialTheme.typography.titleMedium,
                color = colors.onPrimaryContainer,
            )
        }
    }
}

@Composable
private fun EmptyState(onNewChat: () -> Unit, modifier: Modifier = Modifier) {
    val colors = MaterialTheme.colorScheme
    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
        modifier = modifier
            .fillMaxSize()
            .padding(32.dp),
    ) {
        Icon(
            imageVector = Icons.AutoMirrored.Filled.Chat,
            contentDescription = null,
            tint = colors.onSurfaceVariant,
            modifier = Modifier.size(48.dp),
        )
        Spacer(Modifier.size(12.dp))
        Text(
            text = "No chats yet",
            style = MaterialTheme.typography.titleMedium,
            color = colors.onSurface,
        )
        Spacer(Modifier.size(4.dp))
        Text(
            text = "Start a conversation with your own keys.",
            style = MaterialTheme.typography.bodyMedium,
            color = colors.onSurfaceVariant,
        )
        Spacer(Modifier.size(16.dp))
        ExtendedFloatingActionButton(
            onClick = onNewChat,
            icon = { Icon(Icons.Filled.Add, contentDescription = null) },
            text = { Text("New chat") },
            containerColor = colors.primary,
            contentColor = colors.onPrimary,
        )
    }
}

@Composable
private fun DeleteDialog(
    thread: ThreadSummary,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = MaterialTheme.colorScheme
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Delete chat?") },
        text = {
            Text("\"${thread.title.ifBlank { "New chat" }}\" and its messages will be permanently deleted.")
        },
        confirmButton = {
            TextButton(onClick = onConfirm) {
                Text("Delete", color = colors.error)
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) { Text("Cancel") }
        },
    )
}
