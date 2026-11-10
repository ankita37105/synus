package com.nexus.data

import android.content.Context
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow

/**
 * Holds the HMAC-signed session token (30-day TTL) returned by `/api/register` and
 * `/api/login`. Persisted in a private SharedPreferences file and cached in memory
 * so the auth interceptor can read it synchronously on every request. The token is
 * sent as `Authorization: Bearer <token>` and, for the WebSocket, as `?token=`.
 */
class SessionStore(context: Context) {

    private val prefs =
        context.applicationContext.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    @Volatile
    private var cached: String? = prefs.getString(KEY_TOKEN, null)

    private val _session = MutableStateFlow(cached?.let { Session(it, loadUser()) })

    /** Current session, or null when signed out. Reactive for the UI. */
    val session: StateFlow<Session?> = _session.asStateFlow()

    /** The raw bearer token, read synchronously by the auth interceptor. */
    fun token(): String? = cached

    val isSignedIn: Boolean get() = cached != null

    /** Persist a fresh token + user after register/login. */
    fun save(token: String, user: UserDto?) {
        cached = token
        prefs.edit()
            .putString(KEY_TOKEN, token)
            .apply {
                if (user != null) {
                    putString(KEY_USER_ID, user.id)
                    putString(KEY_USER_EMAIL, user.email)
                }
            }
            .apply()
        _session.value = Session(token, user?.let { SessionUser(it.id, it.email) } ?: loadUser())
    }

    /** Clear the token on sign-out or a 401. */
    fun clear() {
        cached = null
        prefs.edit().clear().apply()
        _session.value = null
    }

    private fun loadUser(): SessionUser? {
        val id = prefs.getString(KEY_USER_ID, null) ?: return null
        val email = prefs.getString(KEY_USER_EMAIL, null) ?: return null
        return SessionUser(id, email)
    }

    data class Session(val token: String, val user: SessionUser?)

    data class SessionUser(val id: String, val email: String)

    private companion object {
        const val PREFS = "nexus_session"
        const val KEY_TOKEN = "token"
        const val KEY_USER_ID = "user_id"
        const val KEY_USER_EMAIL = "user_email"
    }
}
