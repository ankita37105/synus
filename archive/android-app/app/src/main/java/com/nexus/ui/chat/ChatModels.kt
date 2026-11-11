package com.nexus.ui.chat

import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * Immutable UI-facing types for the in-app chat screen.
 *
 * These deliberately mirror nothing from the persistence layer directly: the chat UI consumes the
 * [ChatRepository] port, which maps the Room-backed data layer (owned by another role) into these
 * value types. Keeping presentation models separate from entities keeps the screen testable and lets
 * the data layer evolve without touching Compose code.
 */

/** Who authored a line in the conversation. */
internal enum class MessageRole { User, Assistant, System }

/** Delivery state of a single message, surfaced as subtle status affordances in the bubble. */
internal enum class MessageStatus {
    /** User message handed to the backend, not yet acknowledged. */
    Sending,

    /** Assistant message currently being streamed token-by-token. */
    Streaming,

    /** Persisted / fully received. */
    Sent,

    /** Send or stream failed; the bubble offers a retry. */
    Failed,
}

/** One rendered chat line. [id] is stable across optimistic insert and persistence. */
internal data class ChatMessage(
    val id: String,
    val role: MessageRole,
    val text: String,
    val status: MessageStatus,
    val createdAtMillis: Long,
) {
    val isUser: Boolean get() = role == MessageRole.User

    /** Short clock label (local time) shown under each bubble. */
    val timeLabel: String get() = TIME_FORMAT.format(Date(createdAtMillis))

    /** Map to the OpenAI-compatible wire role used by [ChatSender]. */
    fun toWire(): WireMessage = WireMessage(
        role = when (role) {
            MessageRole.User -> "user"
            MessageRole.Assistant -> "assistant"
            MessageRole.System -> "system"
        },
        content = text,
    )

    private companion object {
        val TIME_FORMAT = SimpleDateFormat("HH:mm", Locale.getDefault())
    }
}

/**
 * A model the user can switch between. The list is a lightweight default; the backend (a modest
 * single VPS exposing an OpenAI-compatible gateway) ultimately decides which ids are billable under
 * the BYOK / metered-wholesale key the user configured.
 */
internal data class AiModel(
    val id: String,
    val label: String,
    val hint: String,
)

internal object AiModels {
    /**
     * Curated defaults covering the common price/quality tiers. Intentionally small so the switcher
     * stays a glanceable menu rather than a catalog; a custom id configured in settings still works
     * even when it is not listed here.
     */
    val defaults: List<AiModel> = listOf(
        AiModel("gpt-4o-mini", "GPT-4o mini", "Fast · low cost"),
        AiModel("gpt-4o", "GPT-4o", "Balanced"),
        AiModel("o4-mini", "o4-mini", "Reasoning · cheap"),
        AiModel("claude-3-5-sonnet", "Claude 3.5 Sonnet", "High quality"),
        AiModel("llama-3.1-70b", "Llama 3.1 70B", "Open weights"),
    )

    /** Resolve a human label for [id], falling back to the raw id for custom/unknown models. */
    fun labelFor(id: String): String = defaults.firstOrNull { it.id == id }?.label ?: id
}

/**
 * Everything [ChatScreen] needs to render one conversation. Built by [ChatViewModel] from the
 * repository stream plus any in-flight optimistic/streaming messages.
 */
internal data class ChatUiState(
    val threadId: String,
    val title: String,
    val messages: List<ChatMessage>,
    val selectedModelId: String,
    val models: List<AiModel>,
    val isSending: Boolean,
    val errorBanner: String?,
) {
    /** The composer is disabled only while a send is in flight, so edits can queue naturally. */
    val composerEnabled: Boolean get() = !isSending

    val selectedModelLabel: String get() = AiModels.labelFor(selectedModelId)

    companion object {
        fun initial(threadId: String, title: String): ChatUiState = ChatUiState(
            threadId = threadId,
            title = title,
            messages = emptyList(),
            selectedModelId = AiModels.defaults.first().id,
            models = AiModels.defaults,
            isSending = false,
            errorBanner = null,
        )
    }
}
