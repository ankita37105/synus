package com.nexus.data

import androidx.room.withTransaction
import kotlinx.coroutines.flow.Flow

/**
 * The persistence seam between incoming [SyncEvent]s and Room. It mirrors the web
 * Dexie layer exactly:
 *  - confirmed messages are upserted and clear any optimistic/pending flags;
 *  - the `last_seen_seq_id` watermark only ever moves forward;
 *  - optimistic local echoes are written with `seqId = 0`, `pending = 1`.
 *
 * Non-message events (tool calls, sub-agent deltas, status) carry no durable row of
 * their own — they advance the watermark here and are surfaced as live state by the
 * [NexusSyncClient]. This keeps the on-device store tiny and fully re-derivable.
 */
class SyncRepository(private val db: NexusDatabase) {

    private val messages = db.messageDao()
    private val threads = db.threadDao()
    private val meta = db.metaDao()

    // ---- reactive reads ----------------------------------------------------

    /** Newest-first thread list, live. */
    fun observeThreads(): Flow<List<ThreadEntity>> = threads.observeThreads()

    /** Chronological messages for a thread, live (web `client.messages(threadId)`). */
    fun observeMessages(threadId: String): Flow<List<MessageEntity>> =
        messages.observeThreadMessages(threadId)

    // ---- watermark ---------------------------------------------------------

    /** Highest `seq_id` applied locally; connect replays from here. */
    suspend fun lastSeqId(): Long = meta.value(MetaEntity.LAST_SEQ_KEY) ?: 0L

    /** Advance the watermark monotonically (never backwards). */
    suspend fun setLastSeqId(seqId: Long) {
        if (seqId <= 0) return
        db.withTransaction {
            val current = meta.value(MetaEntity.LAST_SEQ_KEY) ?: 0L
            if (seqId > current) {
                meta.put(MetaEntity(MetaEntity.LAST_SEQ_KEY, seqId))
            }
        }
    }

    // ---- writes ------------------------------------------------------------

    /** Upsert a confirmed message and advance the watermark in one transaction. */
    suspend fun applyMessage(ev: SyncEvent) {
        val p = ev.asMessage()
        if (p.id.isBlank()) return
        val row = MessageEntity(
            id = p.id,
            threadId = p.threadId.ifBlank { ev.threadId },
            role = p.role,
            content = p.content,
            createdAt = p.createdAt ?: ev.createdAt,
            seqId = ev.seqId,
            pending = 0,
            failed = 0,
        )
        db.withTransaction {
            messages.upsert(row)
            val current = meta.value(MetaEntity.LAST_SEQ_KEY) ?: 0L
            if (ev.seqId > current) {
                meta.put(MetaEntity(MetaEntity.LAST_SEQ_KEY, ev.seqId))
            }
        }
    }

    /** Optimistic local echo before the hub confirms it (seqId 0, pending). */
    suspend fun echoLocalMessage(
        id: String,
        threadId: String,
        role: String,
        content: String,
        createdAt: Long = System.currentTimeMillis(),
    ) {
        messages.upsert(
            MessageEntity(
                id = id,
                threadId = threadId,
                role = role,
                content = content,
                createdAt = createdAt,
                seqId = 0,
                pending = 1,
                failed = 0,
            ),
        )
    }

    suspend fun markMessageFailed(id: String) = messages.markFailed(id)

    /** Replace the cached thread list from a REST `GET /api/threads`. */
    suspend fun replaceThreads(dtos: List<ThreadDto>) {
        threads.upsertAll(dtos.map { it.toEntity() })
    }

    /** Apply a batch of REST catch-up events (`GET /api/events`) through one path. */
    suspend fun applyRestEvents(resp: EventsResponse) {
        for (dto in resp.events) {
            normalizeEvent(dto.toJsonElement())?.let { applyEvent(it) }
        }
    }

    /** Route one normalised event: persist messages, advance watermark for the rest. */
    suspend fun applyEvent(ev: SyncEvent): SyncEvent {
        when (ev.kind) {
            SyncEventKind.MESSAGE -> applyMessage(ev)
            else -> setLastSeqId(ev.seqId)
        }
        return ev
    }

    suspend fun clearAll() {
        db.withTransaction {
            messages.clear()
            threads.clear()
            meta.clear()
        }
    }
}

private fun ThreadDto.toEntity(): ThreadEntity =
    ThreadEntity(
        id = id,
        title = title,
        createdAt = createdAt?.let { parseIso(it) } ?: 0L,
    )

private fun parseIso(s: String): Long =
    runCatching { java.time.Instant.parse(s).toEpochMilli() }
        .recoverCatching { java.time.OffsetDateTime.parse(s).toInstant().toEpochMilli() }
        .getOrDefault(0L)

/** Re-serialise a REST [EventDto] into the same JSON shape the WS normaliser expects. */
private fun EventDto.toJsonElement() =
    NexusJson.parseToJsonElement(NexusJson.encodeToString(EventDto.serializer(), this))
