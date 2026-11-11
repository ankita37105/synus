package com.nexus.ui.threads

import kotlinx.coroutines.flow.Flow

/**
 * The port the thread list needs from the persistence layer.
 *
 * Implemented over Room by the data-layer role: [observeThreads] is a reactive query the home screen
 * observes, and the mutating methods create/remove conversations. The integration phase binds the
 * Room-backed implementation to this interface.
 */
internal interface ThreadRepository {

    /** Reactive list of conversations, most-recently-updated first. */
    fun observeThreads(): Flow<List<ThreadSummary>>

    /**
     * Create a new conversation and return its id. [title] is optional; the data layer may derive a
     * default (e.g. "New chat") when it is null or blank.
     */
    suspend fun createThread(title: String? = null): String

    /** Permanently remove a conversation and its messages. */
    suspend fun deleteThread(threadId: String)

    /** Clear the unread badge for a thread, e.g. when it is opened. */
    suspend fun markRead(threadId: String)
}
