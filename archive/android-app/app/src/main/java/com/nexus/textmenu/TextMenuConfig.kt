package com.nexus.textmenu

import android.content.Context

/**
 * Resolved connection settings for the text-selection assistant.
 *
 * Revenue model is BYOK (bring-your-own-key) plus metered wholesale keys only: the user (or the app
 * during sign-in) stores a base URL, an API key and a default model in the shared preferences that
 * the rest of the app writes. This package only reads them — it never prompts for or mutates keys.
 *
 * The OpenAI-compatible backend exposes `POST {baseUrl}/v1/chat/completions`; [baseUrl] therefore
 * holds the origin (no trailing `/v1`). All fields have safe defaults so the sheet degrades to a
 * clear "not configured" error rather than crashing when preferences are empty.
 */
internal data class TextMenuConfig(
    val baseUrl: String,
    val apiKey: String,
    val model: String,
) {
    val isConfigured: Boolean get() = baseUrl.isNotBlank()

    /** Absolute endpoint for the streaming chat-completions call. */
    val chatCompletionsUrl: String
        get() = baseUrl.trimEnd('/') + "/v1/chat/completions"

    companion object {
        /** Shared preference file the app writes connection settings into. Owned by the app/auth role. */
        private const val PREFS = "nexus_prefs"
        private const val KEY_BASE_URL = "base_url"
        private const val KEY_API_KEY = "api_key"
        private const val KEY_MODEL = "model"

        private const val DEFAULT_MODEL = "gpt-4o-mini"

        fun load(context: Context): TextMenuConfig {
            val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
            return TextMenuConfig(
                baseUrl = prefs.getString(KEY_BASE_URL, "").orEmpty().trim(),
                apiKey = prefs.getString(KEY_API_KEY, "").orEmpty().trim(),
                model = prefs.getString(KEY_MODEL, DEFAULT_MODEL).orEmpty().ifBlank { DEFAULT_MODEL },
            )
        }
    }
}
