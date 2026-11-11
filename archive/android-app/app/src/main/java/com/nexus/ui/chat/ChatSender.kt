package com.nexus.ui.chat

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.flowOn
import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import kotlin.coroutines.coroutineContext

/** One message in the OpenAI-compatible wire format. */
internal data class WireMessage(val role: String, val content: String)

/** A full-conversation completion request for one assistant turn. */
internal data class ChatSendRequest(
    val threadId: String,
    val messages: List<WireMessage>,
    val model: String,
)

/** Incremental output of a streamed assistant turn. */
internal sealed interface ChatStreamChunk {
    data class Token(val text: String) : ChatStreamChunk
    data object Completed : ChatStreamChunk
    data class Failed(val message: String) : ChatStreamChunk
}

/**
 * The seam the composer posts through. Kept an interface so [ChatViewModel] is testable with a fake
 * and the transport can be swapped during integration.
 */
internal interface ChatSender {
    fun stream(request: ChatSendRequest): Flow<ChatStreamChunk>
}

/**
 * [ChatSender] built only on [HttpURLConnection] and `org.json`, both in the Android platform, so
 * the chat screen adds no transitive HTTP/JSON dependency. That keeps the app light enough to sit
 * behind a single modest VPS and matches the dependency-free transport the rest of the app uses.
 *
 * Posts the whole conversation to `POST {baseUrl}/v1/chat/completions` with `stream: true` and
 * parses Server-Sent-Events line by line, emitting each `choices[0].delta.content` as a [Token]. The
 * returned [Flow] runs on [Dispatchers.IO] and is cooperative with cancellation, so leaving the chat
 * screen tears the socket down promptly.
 */
internal class HttpChatSender(private val config: ChatConfig) : ChatSender {

    override fun stream(request: ChatSendRequest): Flow<ChatStreamChunk> = flow {
        if (!config.isConfigured) {
            emit(ChatStreamChunk.Failed("Add your API endpoint and key in Nexus settings first."))
            return@flow
        }
        if (request.messages.isEmpty()) {
            emit(ChatStreamChunk.Completed)
            return@flow
        }

        val connection = openConnection()
        try {
            writeRequestBody(connection, request)

            val status = connection.responseCode
            if (status !in 200..299) {
                emit(ChatStreamChunk.Failed(describeHttpError(status, connection)))
                return@flow
            }

            connection.inputStream.bufferedReader().use { reader ->
                var line: String?
                while (reader.readLine().also { line = it } != null) {
                    coroutineContext.ensureActive()
                    val raw = line ?: continue
                    if (!raw.startsWith(DATA_PREFIX)) continue

                    val payload = raw.substring(DATA_PREFIX.length).trim()
                    if (payload.isEmpty()) continue
                    if (payload == DONE_SENTINEL) {
                        emit(ChatStreamChunk.Completed)
                        return@use
                    }

                    val token = extractContent(payload)
                    if (!token.isNullOrEmpty()) emit(ChatStreamChunk.Token(token))
                }
                // Clean EOF without an explicit [DONE] still means the turn is complete.
                emit(ChatStreamChunk.Completed)
            }
        } catch (cancellation: kotlinx.coroutines.CancellationException) {
            throw cancellation
        } catch (t: Throwable) {
            emit(ChatStreamChunk.Failed(t.message?.takeIf { it.isNotBlank() } ?: "Network error."))
        } finally {
            runCatching { connection.disconnect() }
        }
    }.flowOn(Dispatchers.IO)

    private fun openConnection(): HttpURLConnection =
        (URL(config.chatCompletionsUrl).openConnection() as HttpURLConnection).apply {
            requestMethod = "POST"
            doOutput = true
            connectTimeout = 15_000
            readTimeout = 60_000
            setRequestProperty("Content-Type", "application/json")
            setRequestProperty("Accept", "text/event-stream")
            if (config.apiKey.isNotBlank()) {
                setRequestProperty("Authorization", "Bearer ${config.apiKey}")
            }
        }

    private fun writeRequestBody(connection: HttpURLConnection, request: ChatSendRequest) {
        val body = JSONObject().apply {
            put("model", request.model)
            put("stream", true)
            put("messages", JSONArray().apply {
                request.messages.forEach { msg ->
                    put(JSONObject().put("role", msg.role).put("content", msg.content))
                }
            })
        }
        connection.outputStream.use { out ->
            out.write(body.toString().toByteArray(Charsets.UTF_8))
        }
    }

    /** Pull `choices[0].delta.content` out of one SSE JSON frame, tolerating partial/odd shapes. */
    private fun extractContent(payload: String): String? = runCatching {
        val choices = JSONObject(payload).optJSONArray("choices") ?: return null
        if (choices.length() == 0) return null
        val choice = choices.optJSONObject(0) ?: return null
        val delta = choice.optJSONObject("delta") ?: choice.optJSONObject("message")
        delta?.optString("content")?.takeIf { it.isNotEmpty() }
    }.getOrNull()

    private fun describeHttpError(status: Int, connection: HttpURLConnection): String {
        val detail = runCatching {
            connection.errorStream?.bufferedReader()?.use { it.readText() }
        }.getOrNull().orEmpty()

        val friendly = when (status) {
            401, 403 -> "Your API key was rejected. Check it in Nexus settings."
            404 -> "The chat endpoint was not found. Check your base URL."
            429 -> "Rate limited by the provider. Try again in a moment."
            in 500..599 -> "The backend returned an error ($status)."
            else -> "Request failed ($status)."
        }
        val extracted = runCatching {
            JSONObject(detail).optJSONObject("error")?.optString("message")
        }.getOrNull()
        return if (!extracted.isNullOrBlank()) "$friendly $extracted" else friendly
    }

    private companion object {
        const val DATA_PREFIX = "data:"
        const val DONE_SENTINEL = "[DONE]"
    }
}
