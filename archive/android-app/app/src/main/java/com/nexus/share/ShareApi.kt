package com.nexus.share

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.BufferedOutputStream
import java.io.DataOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.util.UUID

/**
 * The seam between the Android share target and the Nexus backend. A share is one HTTP POST that
 * appends a user message to a 24/7 agent thread; the agent (running on the worker) picks it up and
 * acts on it. Kept as an interface so the activity is testable and the transport can be swapped
 * during the integration phase.
 */
internal interface ShareApi {
    suspend fun post(config: ShareConfig, submission: ShareSubmission): ShareResult
}

/**
 * [ShareApi] backed by [HttpURLConnection] and `org.json` only — no third-party HTTP client. That
 * keeps the share path dependency-free and the app small, which matters on the modest single VPS the
 * backend runs on.
 *
 * Posts to `POST {baseUrl}/api/agent/threads/{threadId}/messages`:
 *  - text-only shares send an `application/json` body;
 *  - shares that carry images send `multipart/form-data` with a `payload` JSON part plus one
 *    `file` part per image.
 *
 * All work runs on [Dispatchers.IO]; callers may invoke from the main thread.
 */
internal class HttpShareApi(
    private val connectTimeoutMs: Int = 15_000,
    private val readTimeoutMs: Int = 30_000,
) : ShareApi {

    override suspend fun post(config: ShareConfig, submission: ShareSubmission): ShareResult =
        withContext(Dispatchers.IO) {
            runCatching {
                if (submission.attachments.isEmpty()) {
                    postJson(config, submission)
                } else {
                    postMultipart(config, submission)
                }
            }.getOrElse { t ->
                ShareResult.Failure(t.message?.takeIf { it.isNotBlank() } ?: "Network error")
            }
        }

    // region JSON (text-only) --------------------------------------------------------------------

    private fun postJson(config: ShareConfig, submission: ShareSubmission): ShareResult {
        val body = messageJson(submission).toString().toByteArray(Charsets.UTF_8)
        val conn = open(config, "POST").apply {
            setRequestProperty("Content-Type", "application/json; charset=utf-8")
            setFixedLengthStreamingMode(body.size)
        }
        return conn.useWith {
            BufferedOutputStream(outputStream).use { it.write(body); it.flush() }
            readResult()
        }
    }

    // endregion

    // region Multipart (with images) -------------------------------------------------------------

    private fun postMultipart(config: ShareConfig, submission: ShareSubmission): ShareResult {
        val boundary = "----nexusShare${UUID.randomUUID().toString().replace("-", "")}"
        val conn = open(config, "POST").apply {
            setRequestProperty("Content-Type", "multipart/form-data; boundary=$boundary")
            doOutput = true
            // Streamed in fixed-size chunks so large images never buffer wholly in memory.
            setChunkedStreamingMode(0)
        }
        return conn.useWith {
            DataOutputStream(BufferedOutputStream(outputStream)).use { out ->
                out.writeField(boundary, "payload", messageJson(submission).toString())
                submission.attachments.forEachIndexed { index, att ->
                    out.writeFilePart(boundary, "file", att, index)
                }
                out.writeBytes("--$boundary--$CRLF")
                out.flush()
            }
            readResult()
        }
    }

    private fun DataOutputStream.writeField(boundary: String, name: String, value: String) {
        writeBytes("--$boundary$CRLF")
        writeBytes("Content-Disposition: form-data; name=\"$name\"$CRLF")
        writeBytes("Content-Type: application/json; charset=utf-8$CRLF$CRLF")
        write(value.toByteArray(Charsets.UTF_8))
        writeBytes(CRLF)
    }

    private fun DataOutputStream.writeFilePart(
        boundary: String,
        name: String,
        attachment: ShareAttachment,
        index: Int,
    ) {
        val safeName = attachment.fileName.ifBlank { "image_$index" }
        writeBytes("--$boundary$CRLF")
        writeBytes(
            "Content-Disposition: form-data; name=\"$name\"; filename=\"$safeName\"$CRLF",
        )
        writeBytes("Content-Type: ${attachment.mimeType}$CRLF$CRLF")
        write(attachment.bytes)
        writeBytes(CRLF)
    }

    // endregion

    // region Shared helpers ----------------------------------------------------------------------

    private fun messageJson(submission: ShareSubmission): JSONObject = JSONObject().apply {
        put("kind", "share")
        put("role", "user")
        submission.subject?.let { put("subject", it) }
        submission.text?.let { text ->
            put("text", text)
            if (looksLikeUrl(text)) put("url", text.trim())
        }
        put("attachment_count", submission.attachments.size)
        put(
            "source",
            JSONObject().apply {
                put("channel", "android-share")
                submission.sourcePackage?.let { put("app", it) }
            },
        )
    }

    private fun open(config: ShareConfig, method: String): HttpURLConnection {
        val url = URL("${config.baseUrl}/api/agent/threads/${config.agentThreadId}/messages")
        return (url.openConnection() as HttpURLConnection).apply {
            requestMethod = method
            connectTimeout = connectTimeoutMs
            readTimeout = readTimeoutMs
            doOutput = true
            instanceFollowRedirects = false
            setRequestProperty("Accept", "application/json")
            setRequestProperty("Authorization", "Bearer ${config.token}")
        }
    }

    private fun HttpURLConnection.readResult(): ShareResult {
        val code = responseCode
        return if (code in 200..299) {
            val messageId = runCatching {
                val raw = inputStream.bufferedReader(Charsets.UTF_8).use { it.readText() }
                raw.takeIf { it.isNotBlank() }?.let { JSONObject(it).optString("id").ifBlank { null } }
            }.getOrNull()
            ShareResult.Success(messageId)
        } else {
            val detail = runCatching {
                errorStream?.bufferedReader(Charsets.UTF_8)?.use { it.readText() }
            }.getOrNull()
            ShareResult.Failure(errorReason(code, detail))
        }
    }

    private fun errorReason(code: Int, detail: String?): String {
        val parsed = detail?.takeIf { it.isNotBlank() }?.let {
            runCatching { JSONObject(it).optString("error").ifBlank { null } }.getOrNull()
        }
        return when {
            parsed != null -> parsed
            code == HttpURLConnection.HTTP_UNAUTHORIZED -> "Sign in to Nexus again"
            code == HttpURLConnection.HTTP_FORBIDDEN -> "Not allowed"
            code >= 500 -> "Nexus is unavailable (HTTP $code)"
            else -> "Couldn't share (HTTP $code)"
        }
    }

    /** Run [block] against this connection, always disconnecting afterwards. */
    private inline fun <T> HttpURLConnection.useWith(block: HttpURLConnection.() -> T): T =
        try {
            block()
        } finally {
            disconnect()
        }

    private fun looksLikeUrl(value: String): Boolean {
        val t = value.trim()
        return !t.contains(' ') && (t.startsWith("http://") || t.startsWith("https://"))
    }

    private companion object {
        const val CRLF = "\r\n"
    }
}
