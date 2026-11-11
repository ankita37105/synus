package com.nexus.data

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

/**
 * Request/response DTOs for the nx-hub REST surface (`/api/*`) and the
 * OpenAI-compatible gateway (`/v1/chat/completions`), per docs/API.md. All bodies
 * are JSON; money is integer micro-USD; timestamps are RFC 3339 strings.
 */

// ---- auth ----------------------------------------------------------------------

@Serializable
data class AuthRequest(
    val email: String,
    val password: String,
)

@Serializable
data class UserDto(
    val id: String,
    val email: String,
    @SerialName("created_at") val createdAt: String? = null,
)

@Serializable
data class AuthResponse(
    val token: String,
    val user: UserDto,
)

// ---- threads -------------------------------------------------------------------

@Serializable
data class ThreadDto(
    val id: String,
    val title: String = "",
    @SerialName("created_at") val createdAt: String? = null,
)

@Serializable
data class ThreadsResponse(
    val threads: List<ThreadDto> = emptyList(),
)

// ---- events (pull-based catch-up) ----------------------------------------------

/**
 * One event as returned by `GET /api/events`. `payload` is embedded JSON here; the
 * same tolerant [decodePayload] path handles it after re-serialisation so REST
 * catch-up and the WebSocket stream converge on one [SyncEvent] shape.
 */
@Serializable
data class EventDto(
    @SerialName("seq_id") val seqId: Long = 0,
    @SerialName("thread_id") val threadId: String = "",
    val kind: String = "",
    val payload: JsonElement? = null,
    @SerialName("created_at") val createdAt: String? = null,
)

@Serializable
data class EventsResponse(
    val events: List<EventDto> = emptyList(),
    val head: Long = 0,
)

// ---- keys (BYOK / nexus wholesale) ---------------------------------------------

@Serializable
data class SaveKeyRequest(
    val provider: String,
    val kind: String, // "byok" | "nexus"
    val secret: String? = null,
)

@Serializable
data class KeyDto(
    val id: String,
    val provider: String,
    val kind: String,
    @SerialName("created_at") val createdAt: String? = null,
)

// ---- billing -------------------------------------------------------------------

@Serializable
data class BalanceResponse(
    @SerialName("balance_microusd") val balanceMicroUsd: Long = 0,
    @SerialName("balance_usd") val balanceUsd: Double = 0.0,
)

// ---- gateway chat (OpenAI-compatible) ------------------------------------------

@Serializable
data class ChatMessage(
    val role: String,
    val content: String,
)

@Serializable
data class ChatRequest(
    val model: String,
    val messages: List<ChatMessage>,
    val stream: Boolean = false,
    @SerialName("user") val userId: String? = null,
)

@Serializable
data class ChatChoice(
    val index: Int = 0,
    val message: ChatMessage? = null,
    val delta: ChatDelta? = null,
    @SerialName("finish_reason") val finishReason: String? = null,
)

@Serializable
data class ChatDelta(
    val role: String? = null,
    val content: String? = null,
)

@Serializable
data class ChatUsage(
    @SerialName("prompt_tokens") val promptTokens: Int = 0,
    @SerialName("completion_tokens") val completionTokens: Int = 0,
    @SerialName("total_tokens") val totalTokens: Int = 0,
)

@Serializable
data class ChatCompletionResponse(
    val id: String? = null,
    val model: String? = null,
    val choices: List<ChatChoice> = emptyList(),
    val usage: ChatUsage? = null,
)

/** The error envelope every endpoint returns (`{ "error": { "message": ... } }`). */
@Serializable
data class ApiErrorEnvelope(
    val error: ApiErrorBody? = null,
)

@Serializable
data class ApiErrorBody(
    val message: String? = null,
)
