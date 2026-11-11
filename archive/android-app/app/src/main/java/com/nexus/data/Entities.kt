package com.nexus.data

import androidx.room.ColumnInfo
import androidx.room.Entity
import androidx.room.Index
import androidx.room.PrimaryKey

/**
 * Local vault mirror of the server's per-user `vault.db`, kept in Room so the app
 * reads instantly offline and reconciles on reconnect. The shared sync contract
 * (engine-go/internal/contracts) is append-only: the hub assigns every change a
 * monotonically increasing `seq_id`; this client stores the highest it has applied
 * (`last_seen_seq_id`, see [MetaEntity]) and, on connect, asks only for the tail.
 */

/** A conversation thread. Mirrors contracts.Thread / the web `threads` store. */
@Entity(
    tableName = "threads",
    indices = [Index(value = ["created_at"])],
)
data class ThreadEntity(
    @PrimaryKey
    @ColumnInfo(name = "id")
    val id: String,
    @ColumnInfo(name = "title")
    val title: String = "",
    /** epoch milliseconds */
    @ColumnInfo(name = "created_at")
    val createdAt: Long = 0L,
)

/**
 * A single message. Mirrors the web `StoredMessage`: confirmed server rows carry a
 * real [seqId]; optimistic local echoes are written with `seqId = 0`, [pending] = 1
 * and are cleared / replaced when the hub replays the authoritative copy.
 */
@Entity(
    tableName = "messages",
    indices = [
        Index(value = ["thread_id", "created_at"]),
        Index(value = ["seq_id"]),
        Index(value = ["pending"]),
    ],
)
data class MessageEntity(
    @PrimaryKey
    @ColumnInfo(name = "id")
    val id: String,
    @ColumnInfo(name = "thread_id")
    val threadId: String,
    /** "user" | "assistant" | "system" | "subagent" */
    @ColumnInfo(name = "role")
    val role: String,
    @ColumnInfo(name = "content")
    val content: String,
    /** epoch milliseconds */
    @ColumnInfo(name = "created_at")
    val createdAt: Long,
    /** seq_id of the sync event that produced this row; 0 for un-acked local echoes. */
    @ColumnInfo(name = "seq_id")
    val seqId: Long = 0L,
    /** 1 while an optimistic local echo awaits server confirmation. */
    @ColumnInfo(name = "pending")
    val pending: Int = 0,
    /** 1 when an optimistic send was marked failed. */
    @ColumnInfo(name = "failed")
    val failed: Int = 0,
)

/**
 * Tiny key/value table mirroring the web Dexie `meta` store. Its single tracked row
 * holds `last_seen_seq_id`, the durable sync watermark advanced only forwards.
 */
@Entity(tableName = "sync_meta")
data class MetaEntity(
    @PrimaryKey
    @ColumnInfo(name = "key")
    val key: String,
    @ColumnInfo(name = "value")
    val value: Long,
) {
    companion object {
        /** Key under which `last_seen_seq_id` is stored. */
        const val LAST_SEQ_KEY = "last_seq_id"
    }
}
