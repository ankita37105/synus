package com.nexus.textmenu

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

/** One event in a streamed completion. */
internal sealed interface ChatStreamEvent {
    /** An incremental chunk of assistant text. */
    data class Token(val text: String) : ChatStreamEvent

    /** The stream finished successfully (server sent `[DONE]` or closed the body). */
    data object Completed : ChatStreamEvent

    /** The stream failed; [message] is a short, user-safe description. */
    data class Failed(val message: String) : ChatStreamEvent
}

/**
 * Minimal, dependency-free streaming client for an OpenAI-compatible
 * `POST /v1/chat/completions` endpoint with `stream: true`.
 *
 * Deliberately built on [HttpURLConnection] and `org.json` (both in the Android platform) so the
 * text-selection feature adds no transitive HTTP/JSON dependency — keeping the app light enough to
 * sit behind a single modest VPS backend. Server-Sent-Events framing is parsed line by line: each
 * `data:` line carries a JSON delta whose `choices[0].delta.content` is emitted as a [Token].
 *
 * The returned [Flow] runs on [Dispatchers.IO] and is fully cooperative with cancellation, so
 * collecting it inside a Compose scope that leaves composition tears the socket down promptly.
 */
internal class ChatStreamClient(private val config: TextMenuConfig) {

    /**
     * Stream a reply for [selectedText]. The selection is sent as the user's message under a system
     * instruction that produces a drop-in replacement for the selection, so the result reads well
     * whether the user replaces the text or just reads the answer.
     */
    fun stream(selectedText: String): Flow<ChatStreamEvent> = flow {
        if (!config.isConfigured) {
            emit(ChatStreamEvent.Failed("Add your API endpoint and key in Nexus settings first."))
            return@flow
        }

        val connection = openConnection()
        try {
            writeRequestBody(connection, selectedText)

            val status = connection.responseCode
            if (status !in 200..299) {
                emit(ChatStreamEvent.Failed(describeHttpError(status, connection)))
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
                        emit(ChatStreamEvent.Completed)
                        return@use
                    }

                    val token = extractContent(payload)
                    if (!token.isNullOrEmpty()) emit(ChatStreamEvent.Token(token))
                }
                // Body closed without an explicit [DONE]; treat a clean EOF as completion.
                emit(ChatStreamEvent.Completed)
            }
        } catch (cancellation: kotlinx.coroutines.CancellationException) {
            throw cancellation
        } catch (t: Throwable) {
            emit(ChatStreamEvent.Failed(t.message?.takeIf { it.isNotBlank() } ?: "Network error."))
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

    private fun writeRequestBody(connection: HttpURLConnection, selectedText: String) {
        val body = JSONObject().apply {
            put("model", config.model)
            put("stream", true)
            put(
                "messages",
                JSONArray().apply {
                    put(
                        JSONObject()
                            .put("role", "system")
                            .put("content", SYSTEM_PROMPT),
                    )
                    put(
                        JSONObject()
                            .put("role", "user")
                            .put("content", selectedText),
                    )
                },
            )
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
        // Streaming frames use `delta`; some gateways echo a final non-streamed `message`.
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
        const val SYSTEM_PROMPT =
            "You are Nexus, a writing assistant invoked on a user's selected text. " +
                "Respond with text that can directly replace the selection: improve, rewrite, " +
                "answer, translate, or complete it as the content implies. Return only the result " +
                "text with no preamble, quotes, or explanation."
    }
}
