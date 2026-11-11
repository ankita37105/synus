package com.nexus.data

import androidx.room.Dao
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.Query
import androidx.room.Upsert
import kotlinx.coroutines.flow.Flow

/** Thread reads/writes. The list is reactive so the UI re-renders on every sync delta. */
@Dao
interface ThreadDao {
    /** Newest-first thread list, live. */
    @Query("SELECT * FROM threads ORDER BY created_at DESC")
    fun observeThreads(): Flow<List<ThreadEntity>>

    @Query("SELECT * FROM threads WHERE id = :id LIMIT 1")
    suspend fun byId(id: String): ThreadEntity?

    @Upsert
    suspend fun upsert(thread: ThreadEntity)

    @Upsert
    suspend fun upsertAll(threads: List<ThreadEntity>)

    @Query("DELETE FROM threads")
    suspend fun clear()
}

/** Message reads/writes. */
@Dao
interface MessageDao {
    /** Chronological messages for one thread, live-updated from the sync log. */
    @Query("SELECT * FROM messages WHERE thread_id = :threadId ORDER BY created_at ASC")
    fun observeThreadMessages(threadId: String): Flow<List<MessageEntity>>

    @Query("SELECT * FROM messages WHERE pending = 1 ORDER BY created_at ASC")
    suspend fun pending(): List<MessageEntity>

    @Query("SELECT * FROM messages WHERE id = :id LIMIT 1")
    suspend fun byId(id: String): MessageEntity?

    /** Upsert a message, replacing any row (optimistic or confirmed) with the same id. */
    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun upsert(message: MessageEntity)

    @Query("UPDATE messages SET pending = 0, failed = 1 WHERE id = :id")
    suspend fun markFailed(id: String)

    @Query("DELETE FROM messages")
    suspend fun clear()
}

/** Key/value metadata — in practice the single `last_seen_seq_id` watermark row. */
@Dao
interface MetaDao {
    @Query("SELECT value FROM sync_meta WHERE key = :key LIMIT 1")
    suspend fun value(key: String): Long?

    @Insert(onConflict = OnConflictStrategy.REPLACE)
    suspend fun put(row: MetaEntity)

    @Query("DELETE FROM sync_meta")
    suspend fun clear()
}
