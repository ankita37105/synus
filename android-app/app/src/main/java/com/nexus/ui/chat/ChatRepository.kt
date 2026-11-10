package com.nexus.ui.chat

import kotlinx.coroutines.flow.Flow

/**
 * The port the chat UI needs from the persistence layer.
 *
 * The data-layer role implements this over Room: [observeMessages] is a reactive query the screen
 * observes, and the write methods persist optimistic messages so a process death mid-conversation
 * loses nothing. The UI never touches Room entities — it speaks only in [ChatMessage]. The
 * integration phase binds the Room-backed implementation to this interface.
 *
 * All methods preserve caller-supplied [ChatMessage.id]s so the ViewModel can reconcile an
 * optimistic transient with its persisted counterpart by id, avoiding duplicate bubbles.
 */
internal interface ChatRepository {

    /** Reactive history for [threadId], oldest first. Emits again whenever the thread changes. */
    fun observeMessages(threadId: String): Flow<List<ChatMessage>>

    /** Persist a user message exactly as given (same id). Returns the stored row. */
    suspend fun appendUserMessage(threadId: String, message: ChatMessage): ChatMessage

    /** Insert or update an assistant message (used as streaming tokens accumulate and on completion). */
    suspend fun upsertAssistantMessage(threadId: String, message: ChatMessage)

    /** The user's preferred model id, persisted across sessions. Emits the current value immediately. */
    fun observePreferredModel(): Flow<String>

    /** Persist the model the user picked in the switcher. */
    suspend fun setPreferredModel(modelId: String)
}
