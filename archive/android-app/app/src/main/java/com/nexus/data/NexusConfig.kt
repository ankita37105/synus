package com.nexus.data

/**
 * Where the client talks to nx-hub. One origin serves REST (`/api`), the gateway
 * (`/v1`) and the sync socket (`/ws`); TLS is terminated by Coolify's proxy, so use
 * `https://` + `wss://` in production. Override [baseUrl] per build/flavour.
 */
data class NexusConfig(
    /** Origin only, no trailing slash, e.g. `https://hub.example.com`. */
    val baseUrl: String = DEFAULT_BASE_URL,
) {
    /** Base URL Retrofit needs, guaranteed to end in `/`. */
    val httpBaseUrl: String get() = if (baseUrl.endsWith("/")) baseUrl else "$baseUrl/"

    /** `wss://host/ws` (or `ws://` for plain-HTTP dev origins). */
    val wsUrl: String
        get() {
            val origin = baseUrl.trimEnd('/')
            val ws = when {
                origin.startsWith("https://") -> "wss://" + origin.removePrefix("https://")
                origin.startsWith("http://") -> "ws://" + origin.removePrefix("http://")
                else -> origin
            }
            return "$ws/ws"
        }

    companion object {
        /** Points at the local dev hub by default; release builds override this. */
        const val DEFAULT_BASE_URL = "http://10.0.2.2:8080"
    }
}
