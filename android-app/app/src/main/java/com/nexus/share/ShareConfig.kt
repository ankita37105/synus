package com.nexus.share

import android.content.Context

/**
 * Backend coordinates for posting shared content, read from the app's shared preferences.
 *
 * The main app writes [KEY_BASE_URL] and [KEY_TOKEN] when the user signs in (BYOK / metered
 * wholesale key auth); this activity only reads them. [agentThreadId] identifies the always-on
 * "24/7 agent" thread that shares land in — the app may override [KEY_THREAD] once the user picks a
 * default thread, otherwise [DEFAULT_THREAD] is used.
 */
internal data class ShareConfig(
    val baseUrl: String,
    val token: String,
    val agentThreadId: String,
) {
    companion object {
        /** Shared with the rest of the app; the sign-in flow owns writes to these keys. */
        const val PREFS_NAME = "nexus"
        const val KEY_BASE_URL = "base_url"
        const val KEY_TOKEN = "token"
        const val KEY_THREAD = "share_thread_id"

        /** The well-known id of the always-on agent thread shares default to. */
        const val DEFAULT_THREAD = "primary"

        /**
         * Build a config from stored preferences, or `null` when the user has not signed in yet
         * (no base URL or token). A missing thread id falls back to [DEFAULT_THREAD].
         */
        fun from(context: Context): ShareConfig? {
            val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            val baseUrl = prefs.getString(KEY_BASE_URL, null)?.trim()?.trimEnd('/')
            val token = prefs.getString(KEY_TOKEN, null)?.trim()
            if (baseUrl.isNullOrEmpty() || token.isNullOrEmpty()) return null

            val thread = prefs.getString(KEY_THREAD, null)?.trim()?.ifEmpty { null } ?: DEFAULT_THREAD
            return ShareConfig(baseUrl = baseUrl, token = token, agentThreadId = thread)
        }
    }
}
