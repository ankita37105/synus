package com.nexus.ui.threads

import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.catch
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.launch

/**
 * Presentation logic for the home screen's thread list.
 *
 * Observes [ThreadRepository] reactively and exposes creation/deletion as suspend-backed intents.
 * Creating a thread returns the new id through [onThreadCreated] so the caller can navigate straight
 * into it. No Android/Compose types leak in, so this is unit-testable with a fake repository.
 */
internal class ThreadsViewModel(
    private val repository: ThreadRepository,
) : ViewModel() {

    private val errorBanner = MutableStateFlow<String?>(null)

    private val threadsStream = repository.observeThreads()
        .map<List<ThreadSummary>, Result<List<ThreadSummary>>> { Result.success(it) }
        .catch { emit(Result.failure(it)) }

    val uiState: StateFlow<ThreadsUiState> = combine(threadsStream, errorBanner) { result, error ->
        result.fold(
            onSuccess = { threads ->
                ThreadsUiState(threads = threads, isLoading = false, errorBanner = error)
            },
            onFailure = {
                ThreadsUiState(
                    threads = emptyList(),
                    isLoading = false,
                    errorBanner = error ?: "Couldn't load your chats.",
                )
            },
        )
    }.stateIn(
        scope = viewModelScope,
        started = SharingStarted.WhileSubscribed(STOP_TIMEOUT_MS),
        initialValue = ThreadsUiState.Loading,
    )

    /** Create a new conversation; [onThreadCreated] receives its id for navigation. */
    fun createThread(onThreadCreated: (String) -> Unit) {
        viewModelScope.launch {
            runCatching { repository.createThread() }
                .onSuccess { onThreadCreated(it) }
                .onFailure { errorBanner.value = "Couldn't start a new chat." }
        }
    }

    fun deleteThread(threadId: String) {
        viewModelScope.launch {
            runCatching { repository.deleteThread(threadId) }
                .onFailure { errorBanner.value = "Couldn't delete that chat." }
        }
    }

    fun openThread(threadId: String, onOpen: (String) -> Unit) {
        viewModelScope.launch { runCatching { repository.markRead(threadId) } }
        onOpen(threadId)
    }

    fun dismissError() {
        errorBanner.value = null
    }

    internal class Factory(
        private val repository: ThreadRepository,
    ) : ViewModelProvider.Factory {
        @Suppress("UNCHECKED_CAST")
        override fun <T : ViewModel> create(modelClass: Class<T>): T {
            require(modelClass.isAssignableFrom(ThreadsViewModel::class.java)) {
                "Unknown ViewModel class ${modelClass.name}"
            }
            return ThreadsViewModel(repository) as T
        }
    }

    private companion object {
        const val STOP_TIMEOUT_MS = 5_000L
    }
}
