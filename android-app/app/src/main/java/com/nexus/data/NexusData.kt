package com.nexus.data

import android.content.Context

/**
 * Composition root for the data layer. One instance wires the Room database, the
 * session store, the REST/gateway client and the WebSocket sync client together so
 * feature modules (chat, threads, overlay, share) depend on a single, already-wired
 * object rather than constructing the stack themselves.
 *
 * ```
 * val data = NexusData.get(context)
 * data.sync.open()
 * val messages = data.sync.messages(threadId)   // Flow<List<MessageEntity>>
 * ```
 */
class NexusData private constructor(
    val config: NexusConfig,
    val db: NexusDatabase,
    val session: SessionStore,
    val apiClient: NexusApiClient,
    val repo: SyncRepository,
    val sync: NexusSyncClient,
) {
    val api: NexusApi get() = apiClient.api

    /** Persist credentials after a successful register/login. */
    fun onAuthenticated(auth: AuthResponse) {
        session.save(auth.token, auth.user)
    }

    /** Sign out: clear token, stop syncing and wipe the (re-derivable) local cache. */
    suspend fun signOut() {
        sync.close()
        session.clear()
        repo.clearAll()
    }

    companion object {
        @Volatile
        private var instance: NexusData? = null

        fun get(
            context: Context,
            config: NexusConfig = NexusConfig(),
            enableLogging: Boolean = false,
        ): NexusData =
            instance ?: synchronized(this) {
                instance ?: build(context.applicationContext, config, enableLogging)
                    .also { instance = it }
            }

        private fun build(
            appContext: Context,
            config: NexusConfig,
            enableLogging: Boolean,
        ): NexusData {
            val db = NexusDatabase.get(appContext)
            val session = SessionStore(appContext)
            val apiClient = NexusApiClient(config, session, enableLogging)
            val repo = SyncRepository(db)
            val sync = NexusSyncClient(
                config = config,
                okHttp = apiClient.okHttp,
                repo = repo,
                session = session,
            )
            return NexusData(config, db, session, apiClient, repo, sync)
        }
    }
}
