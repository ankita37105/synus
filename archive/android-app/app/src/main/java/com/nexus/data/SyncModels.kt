package com.nexus.data

import android.util.Base64
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.longOrNull
import java.time.Instant
import java.time.OffsetDateTime
import java.time.format.DateTimeParseException

/**
 * Client mirror of engine-go/internal/contracts, kept byte-compatible with the web
 * panel's `sync/types.ts` + `syncClient.ts`. The hub appends every message / tool
 * call / sub-agent event to `sync_events` keyed by an autoincrement `seq_id`;
 * clients replay from `last_seen_seq_id` then stream live.
 *
 * Frames are normalised defensively: the hub may emit snake_case (`seq_id`), Go's
 * default PascalCase (`SeqID`), or camelCase; timestamps may be RFC 3339 strings or
 * epoch numbers; and `payload` may be an embedded JSON object, a JSON string, or
 * Go's base64 encoding of `[]byte`. [normalizeEvent] tolerates all of these, exactly
 * like the web `normalizeEvent`.
 */

/** Shared, lenient JSON codec for all wire parsing/encoding in the data layer. */
val NexusJson: Json = Json {
    ignoreUnknownKeys = true
    isLenient = true
    encodeDefaults = true
    explicitNulls = false
}

enum class SyncEventKind(val wire: String) {
    MESSAGE("message"),
    TOOL_CALL("tool_call"),
    SUBAGENT_DELTA("subagent_delta"),
    STATUS("status"),
    ;

    companion object {
        fun fromWire(s: String?): SyncEventKind? = entries.firstOrNull { it.wire == s }
    }
}

/** A single replayable event, normalised from a hub frame. `payload` stays raw JSON. */
data class SyncEvent(
    val seqId: Long,
    val threadId: String,
    val kind: SyncEventKind,
    val payload: JsonObject,
    /** epoch milliseconds */
    val createdAt: Long,
)

/** First frame a client sends after the socket opens (mirrors web `HelloFrame`). */
data class HelloFrame(val lastSeqId: Long) {
    fun encode(): String = """{"last_seq_id":$lastSeqId}"""
}

// ---- typed payloads (decoded on demand, tolerant of field casing) --------------

data class MessagePayload(
    val id: String,
    val threadId: String,
    val role: String,
    val content: String,
    val createdAt: Long?,
)

data class ToolCallPayload(
    val id: String,
    val threadId: String,
    val name: String,
    val args: JsonElement?,
    val result: JsonElement?,
    val status: String, // "start" | "ok" | "error"
)

data class SubAgentDeltaPayload(
    val nodeId: String,
    val threadId: String,
    val name: String,
    val model: String?,
    val status: String, // "running" | "done" | "error"
    val delta: String?,
    val summary: String?,
)

data class StatusPayload(
    val threadId: String,
    val state: String, // "idle" | "thinking" | "streaming" | "error"
    val detail: String?,
)

/** Accumulated sub-agent state across deltas (mirrors web `SubAgentState`). */
data class SubAgentState(
    val base: SubAgentDeltaPayload,
    /** full accumulated output across deltas */
    val output: String,
    val updatedAt: Long,
)

// ---- wire normalisation --------------------------------------------------------

/** First non-null, non-JsonNull value among [keys] (case variants). */
private fun JsonObject.pick(vararg keys: String): JsonElement? {
    for (k in keys) {
        val v = this[k]
        if (v != null && v !is JsonNull) return v
    }
    return null
}

private fun JsonElement?.asString(): String? =
    (this as? JsonPrimitive)?.contentOrNull

/** Epoch milliseconds from a number (seconds or ms) or an RFC 3339 string. */
fun toEpochMs(v: JsonElement?): Long {
    when (v) {
        is JsonPrimitive -> {
            if (!v.isString) {
                val n = v.longOrNull ?: v.contentOrNull?.toDoubleOrNull()?.toLong()
                if (n != null) return if (n < 1_000_000_000_000L) n * 1000L else n
            }
            val s = v.contentOrNull ?: return System.currentTimeMillis()
            s.toLongOrNull()?.let { return if (it < 1_000_000_000_000L) it * 1000L else it }
            return parseRfc3339(s) ?: System.currentTimeMillis()
        }
        else -> return System.currentTimeMillis()
    }
}

private fun parseRfc3339(s: String): Long? =
    try {
        Instant.parse(s).toEpochMilli()
    } catch (_: DateTimeParseException) {
        try {
            OffsetDateTime.parse(s).toInstant().toEpochMilli()
        } catch (_: DateTimeParseException) {
            null
        }
    }

/**
 * Decode a `payload` field into a JsonObject. Accepts an embedded object, a JSON
 * string, or Go's base64 of a JSON `[]byte`. Falls back to `{"text": raw}`.
 */
fun decodePayload(raw: JsonElement?): JsonObject {
    when (raw) {
        null, JsonNull -> return JsonObject(emptyMap())
        is JsonObject -> return raw
        is JsonPrimitive -> {
            if (!raw.isString) return JsonObject(emptyMap())
            val str = raw.content
            runCatching { NexusJson.parseToJsonElement(str) }.getOrNull()
                ?.let { if (it is JsonObject) return it }
            runCatching {
                val decoded = String(Base64.decode(str, Base64.DEFAULT), Charsets.UTF_8)
                NexusJson.parseToJsonElement(decoded)
            }.getOrNull()?.let { if (it is JsonObject) return it }
            return JsonObject(mapOf("text" to JsonPrimitive(str)))
        }
        else -> return JsonObject(emptyMap())
    }
}

/** Normalise one hub frame (tolerant of field casing) into a [SyncEvent], or null. */
fun normalizeEvent(input: JsonElement?): SyncEvent? {
    val o = input as? JsonObject ?: return null
    val kind = SyncEventKind.fromWire(o.pick("kind", "Kind").asString()) ?: return null
    val seqId = o.pick("seqId", "seq_id", "SeqID")?.let { el ->
        (el as? JsonPrimitive)?.longOrNull
            ?: (el as? JsonPrimitive)?.contentOrNull?.toLongOrNull()
    } ?: 0L
    return SyncEvent(
        seqId = seqId,
        threadId = o.pick("threadId", "thread_id", "ThreadID").asString().orEmpty(),
        kind = kind,
        payload = decodePayload(o.pick("payload", "Payload")),
        createdAt = toEpochMs(o.pick("createdAt", "created_at", "CreatedAt")),
    )
}

// ---- typed payload extractors (tolerant of casing) -----------------------------

fun SyncEvent.asMessage(): MessagePayload {
    val p = payload
    return MessagePayload(
        id = p.pick("id", "ID").asString().orEmpty(),
        threadId = p.pick("threadId", "thread_id", "ThreadID").asString().ifNullOrBlank(threadId),
        role = p.pick("role", "Role").asString() ?: "assistant",
        content = p.pick("content", "Content", "text").asString().orEmpty(),
        createdAt = p.pick("createdAt", "created_at", "CreatedAt")?.let { toEpochMs(it) },
    )
}

fun SyncEvent.asToolCall(): ToolCallPayload {
    val p = payload
    return ToolCallPayload(
        id = p.pick("id", "ID").asString().orEmpty(),
        threadId = p.pick("threadId", "thread_id", "ThreadID").asString().ifNullOrBlank(threadId),
        name = p.pick("name", "Name").asString().orEmpty(),
        args = p.pick("args", "Args"),
        result = p.pick("result", "Result"),
        status = p.pick("status", "Status").asString() ?: "start",
    )
}

fun SyncEvent.asSubAgentDelta(): SubAgentDeltaPayload {
    val p = payload
    return SubAgentDeltaPayload(
        nodeId = p.pick("nodeId", "node_id", "NodeID", "id").asString().orEmpty(),
        threadId = p.pick("threadId", "thread_id", "ThreadID").asString().ifNullOrBlank(threadId),
        name = p.pick("name", "Name").asString().orEmpty(),
        model = p.pick("model", "Model").asString(),
        status = p.pick("status", "Status").asString() ?: "running",
        // tolerate both the typed `delta` field and the API.md example's `text`.
        delta = p.pick("delta", "Delta", "text").asString(),
        summary = p.pick("summary", "Summary").asString(),
    )
}

fun SyncEvent.asStatus(): StatusPayload {
    val p = payload
    return StatusPayload(
        threadId = p.pick("threadId", "thread_id", "ThreadID").asString().ifNullOrBlank(threadId),
        state = p.pick("state", "State").asString() ?: "idle",
        detail = p.pick("detail", "Detail").asString(),
    )
}

private fun String?.ifNullOrBlank(fallback: String): String =
    if (this.isNullOrBlank()) fallback else this
