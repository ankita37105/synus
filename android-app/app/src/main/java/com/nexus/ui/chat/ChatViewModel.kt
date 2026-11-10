package com.nexus.ui.chat

import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.util.UUID

/**
 * Presentation logic for one conversation.
 *
 * The screen's state is the persisted history (observed reactively from [ChatRepository]) overlaid
 * with any in-flight *transient* messages — the optimistic user bubble and the assistant bubble that
 * fills in as tokens stream. A transient is keyed by a stable id and drops out of the overlay the
 * moment the repository re-emits a persisted row with the same id, so there is never a duplicate and
 * the UI survives process death: whatever was persisted comes back on the next collect.
 *
 * No Android or Compose types leak in here, so the whole class is unit-testable with a fake
 * repository and a fake [ChatSender].
 */
internal class ChatViewModel(
    private val threadId: String,
    private val title: String,
    private val repository: ChatRepository,
    private val sender: ChatSender,
) : ViewModel() {

    private val transients = MutableStateFlow<List<ChatMessage>>(emptyList())
    private val errorBanner = MutableStateFlow<String?>(null)

    val uiState: StateFlow<ChatUiState> = combine(
        repository.observeMessages(threadId),
        transients,
        repository.observePreferredModel(),
        errorBanner,
    ) { history, pending, modelId, error ->
        // Overlay only transients the persisted history has not yet caught up with.
        val overlay = pending.filter { p -> history.none { it.id == p.id } }
        val merged = (history + overlay).sortedBy { it.createdAtMillis }
        ChatUiState(
            threadId = threadId,
            title = title,
            messages = merged,
            selectedModelId = modelId.ifBlank { AiModels.defaults.first().id },
            models = AiModels.defaults,
            isSending = overlay.any { it.status == MessageStatus.Sending || it.status == MessageStatus.Streaming },
            errorBanner = error,
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(STOP_TIMEOUT_MS),
        initialValue = ChatUiState.initial(threadId, title),
    )

    /** Persist the model the user picked; the switcher reflects it via the repository stream. */
    fun selectModel(modelId: String) {
        viewModelScope.launch { repository.setPreferredModel(modelId) }
    }

    fun dismissError() {
        errorBanner.value = null
    }

    /** Send [text] as a new user turn and stream the assistant reply. No-op while already sending. */
    fun send(text: String) {
        val trimmed = text.trim()
        if (trimmed.isEmpty() || uiState.value.isSending) return
        errorBanner.value = null

        val now = System.currentTimeMillis()
        val model = uiState.value.selectedModelId
        // History (persisted + any settled transients) that precedes this turn, in wire form.
        val priorWire = uiState.value.messages.map { it.toWire() }

        val userMessage = ChatMessage(
            id = UUID.randomUUID().toString(),
            role = MessageRole.User,
            text = trimmed,
            status = MessageStatus.Sending,
            createdAtMillis = now,
        )
        val assistantMessage = ChatMessage(
            id = UUID.randomUUID().toString(),
            role = MessageRole.Assistant,
            text = "",
            status = MessageStatus.Streaming,
            createdAtMillis = now + 1,
        )
        addTransient(userMessage)
        addTransient(assistantMessage)

        viewModelScope.launch {
            val persisted = runCatching { repository.appendUserMessage(threadId, userMessage) }
            if (persisted.isFailure) {
                replaceTransient(userMessage.copy(status = MessageStatus.Failed))
                replaceTransient(
                    assistantMessage.copy(
                        status = MessageStatus.Failed,
                        text = "Couldn't send your message.",
                    ),
                )
                errorBanner.value = "Couldn't reach Nexus. Check your connection."
                return@launch
            }
            replaceTransient(userMessage.copy(status = MessageStatus.Sent))

            val request = ChatSendRequest(
                threadId = threadId,
                messages = priorWire + userMessage.toWire(),
                model = model,
            )

            val builder = StringBuilder()
            sender.stream(request).collect { chunk ->
                when (chunk) {
                    is ChatStreamChunk.Token -> {
                        builder.append(chunk.text)
                        replaceTransient(
                            assistantMessage.copy(
                                text = builder.toString(),
                                status = MessageStatus.Streaming,
                            ),
                        )
                    }

                    ChatStreamChunk.Completed -> {
                        val finalText = builder.toString().ifBlank { "(no response)" }
                        val finalMessage = assistantMessage.copy(
                            text = finalText,
                            status = MessageStatus.Sent,
                        )
                        replaceTransient(finalMessage)
                        runCatching { repository.upsertAssistantMessage(threadId, finalMessage) }
                    }

                    is ChatStreamChunk.Failed -> {
                        replaceTransient(
                            assistantMessage.copy(
                                text = builder.toString(),
                                status = MessageStatus.Failed,
                            ),
                        )
                        errorBanner.value = chunk.message
                    }
                }
            }
        }
    }

    private fun addTransient(message: ChatMessage) {
        transients.update { it + message }
    }

    private fun replaceTransient(message: ChatMessage) {
        transients.update { list -> list.map { if (it.id == message.id) message else it } }
    }

    /**
     * Builds a [ChatViewModel] for a specific thread. The nav graph / integration layer supplies the
     * Room-backed [ChatRepository] and the HTTP-backed [ChatSender].
     */
    internal class Factory(
        private val threadId: String,
        private val title: String,
        private val repository: ChatRepository,
        private val sender: ChatSender,
    ) : ViewModelProvider.Factory {
        @Suppress("UNCHECKED_CAST")
        override fun <T : ViewModel> create(modelClass: Class<T>): T {
            require(modelClass.isAssignableFrom(ChatViewModel::class.java)) {
                "Unknown ViewModel class ${modelClass.name}"
            }
            return ChatViewModel(threadId, title, repository, sender) as T
        }
    }

    private companion object {
        const val STOP_TIMEOUT_MS = 5_000L
    }
}
