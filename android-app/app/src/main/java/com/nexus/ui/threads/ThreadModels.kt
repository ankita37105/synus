package com.nexus.ui.threads

import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Date
import java.util.Locale

/**
 * UI-facing types for the thread list — the app's home surface, a Telegram-style roster of
 * conversations. Mapped from the Room-backed data layer (another role) by [ThreadRepository] so the
 * list never depends on persistence entities.
 */

/** One row in the thread list. */
internal data class ThreadSummary(
    val id: String,
    val title: String,
    val lastMessagePreview: String,
    val updatedAtMillis: Long,
    val unreadCount: Int,
    val modelLabel: String,
) {
    val hasUnread: Boolean get() = unreadCount > 0

    /** Relative-ish timestamp: clock for today, weekday this week, otherwise a short date. */
    val timeLabel: String get() = formatTimestamp(updatedAtMillis)

    private companion object {
        val TIME = SimpleDateFormat("HH:mm", Locale.getDefault())
        val WEEKDAY = SimpleDateFormat("EEE", Locale.getDefault())
        val DATE = SimpleDateFormat("dd MMM", Locale.getDefault())

        fun formatTimestamp(millis: Long): String {
            if (millis <= 0L) return ""
            val now = Calendar.getInstance()
            val then = Calendar.getInstance().apply { timeInMillis = millis }
            val sameDay = now.get(Calendar.YEAR) == then.get(Calendar.YEAR) &&
                now.get(Calendar.DAY_OF_YEAR) == then.get(Calendar.DAY_OF_YEAR)
            val withinWeek = now.timeInMillis - millis < 7L * 24 * 60 * 60 * 1000
            val date = Date(millis)
            return when {
                sameDay -> TIME.format(date)
                withinWeek -> WEEKDAY.format(date)
                else -> DATE.format(date)
            }
        }
    }
}

/** State for the thread list screen. */
internal data class ThreadsUiState(
    val threads: List<ThreadSummary>,
    val isLoading: Boolean,
    val errorBanner: String?,
) {
    val isEmpty: Boolean get() = !isLoading && threads.isEmpty()

    companion object {
        val Loading = ThreadsUiState(threads = emptyList(), isLoading = true, errorBanner = null)
    }
}
