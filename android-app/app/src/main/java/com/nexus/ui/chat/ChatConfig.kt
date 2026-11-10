package com.nexus.ui.chat

import android.content.Context

/**
 * Connection settings for the in-app chat transport, read from the app's shared preferences.
 *
 * Revenue is BYOK plus metered wholesale keys only: the sign-in / settings flow (owned by the app
 * role) writes a base URL, an API key and a default model; this screen only reads them. The backend
 * is a single modest VPS exposing an OpenAI-compatible `POST {baseUrl}/v1/chat/completions`, so
 * [baseUrl] holds just the origin without a trailing `/v1`.
 *
 * Keys and the prefs file name match the text-selection assistant's config so a user configures the
 * product once; the integration phase reconciles any naming drift across roles.
 */
internal data class ChatConfig(
    val baseUrl: String,
    val apiKey: String,
    val defaultModel: String,
) {
    val isConfigured: Boolean get() = baseUrl.isNotBlank()

    /** Absolute endpoint for the streaming chat-completions call. */
    val chatCompletionsUrl: String
        get() = baseUrl.trimEnd('/') + "/v1/chat/completions"

    companion object {
        private const val PREFS = "nexus_prefs"
        private const val KEY_BASE_URL = "base_url"
        private const val KEY_API_KEY = "api_key"
        private const val KEY_MODEL = "model"

        private const val DEFAULT_MODEL = "gpt-4o-mini"

        fun load(context: Context): ChatConfig {
            val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            return ChatConfig(
                baseUrl = prefs.getString(KEY_BASE_URL, "").orEmpty().trim(),
                apiKey = prefs.getString(KEY_API_KEY, "").orEmpty().trim(),
                defaultModel = prefs.getString(KEY_MODEL, DEFAULT_MODEL)
                    .orEmpty().ifBlank { DEFAULT_MODEL },
            )
        }
    }
}
