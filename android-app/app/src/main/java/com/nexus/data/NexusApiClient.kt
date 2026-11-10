package com.nexus.data

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.flowOn
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.Interceptor
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.logging.HttpLoggingInterceptor
import retrofit2.HttpException
import retrofit2.Retrofit
import retrofit2.converter.kotlinx.serialization.asConverterFactory
import java.io.IOException
import java.util.concurrent.TimeUnit

/**
 * Builds the OkHttp + Retrofit stack that talks to nx-hub and owns the one shared
 * [OkHttpClient] (also reused by the WebSocket sync client, so the app keeps a
 * single connection pool — important on a phone and friendly to the 4 GB VPS).
 *
 * The [AuthInterceptor] attaches the bearer token to every non-public request and
 * clears the session on a 401, matching the server's stateless-token contract.
 */
class NexusApiClient(
    val config: NexusConfig,
    val session: SessionStore,
    enableLogging: Boolean = false,
) {
    private val jsonMedia = "application/json".toMediaType()

    /** Shared transport: timeouts tuned for a modest single VPS, pings for the WS. */
    val okHttp: OkHttpClient = OkHttpClient.Builder()
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(60, TimeUnit.SECONDS)
        .writeTimeout(30, TimeUnit.SECONDS)
        .pingInterval(25, TimeUnit.SECONDS) // keep the sync socket alive through NAT/proxies
        .addInterceptor(AuthInterceptor(session))
        .apply {
            if (enableLogging) {
                addInterceptor(
                    HttpLoggingInterceptor().apply { level = HttpLoggingInterceptor.Level.BASIC },
                )
            }
        }
        .build()

    val api: NexusApi = Retrofit.Builder()
        .baseUrl(config.httpBaseUrl)
        .client(okHttp)
        .addConverterFactory(NexusJson.asConverterFactory(jsonMedia))
        .build()
        .create(NexusApi::class.java)

    /**
     * Stream a chat completion, yielding assistant text deltas as they arrive. Sends
     * `stream: true` and parses the OpenAI-style SSE (`data: {json}` lines, closed by
     * `data: [DONE]`). The flow runs on IO and closes the response when collection ends.
     */
    fun chatStream(request: ChatRequest): Flow<String> = flow {
        val body = NexusJson.encodeToString(ChatRequest.serializer(), request.copy(stream = true))
        val httpReq = Request.Builder()
            .url(config.httpBaseUrl + "v1/chat/completions")
            .post(body.toRequestBody(jsonMedia))
            .header("Accept", "text/event-stream")
            .build()

        okHttp.newCall(httpReq).execute().use { resp ->
            if (!resp.isSuccessful) {
                throw ApiException(resp.code, errorMessageFrom(resp) ?: "chat stream failed")
            }
            val source = resp.body?.source() ?: return@use
            while (!source.exhausted()) {
                val line = source.readUtf8Line() ?: break
                if (line.isBlank() || !line.startsWith("data:")) continue
                val data = line.removePrefix("data:").trim()
                if (data == "[DONE]") break
                val delta = parseStreamDelta(data) ?: continue
                if (delta.isNotEmpty()) emit(delta)
            }
        }
    }.flowOn(Dispatchers.IO)

    /** Pull `choices[0].delta.content` out of one SSE chunk, tolerating odd shapes. */
    private fun parseStreamDelta(data: String): String? =
        runCatching {
            val root = NexusJson.parseToJsonElement(data).jsonObject
            val choices = root["choices"] ?: return null
            val first = (choices as? kotlinx.serialization.json.JsonArray)?.firstOrNull()
                ?: return null
            val delta = first.jsonObject["delta"]?.jsonObject ?: return null
            delta["content"]?.jsonPrimitive?.contentOrNullSafe()
        }.getOrNull()

    private fun kotlinx.serialization.json.JsonPrimitive.contentOrNullSafe(): String? =
        if (this is kotlinx.serialization.json.JsonNull) null else content

    /** Extract the hub's error envelope message from a failed response, if present. */
    private fun errorMessageFrom(resp: Response): String? =
        runCatching {
            val raw = resp.peekBody(64 * 1024).string()
            NexusJson.decodeFromString(ApiErrorEnvelope.serializer(), raw).error?.message
        }.getOrNull()
}

/**
 * Adds `Authorization: Bearer <token>` to every request except the public auth
 * endpoints, and drops the session if the hub answers 401 so the UI can re-auth.
 */
class AuthInterceptor(private val session: SessionStore) : Interceptor {

    override fun intercept(chain: Interceptor.Chain): Response {
        val original = chain.request()
        val path = original.url.encodedPath
        val request =
            if (isPublic(path) || original.header("Authorization") != null) {
                original
            } else {
                val token = session.token()
                if (token.isNullOrEmpty()) original
                else original.newBuilder()
                    .header("Authorization", "Bearer $token")
                    .build()
            }

        val response = chain.proceed(request)
        if (response.code == 401 && !isPublic(path)) {
            session.clear()
        }
        return response
    }

    private fun isPublic(path: String): Boolean =
        path.endsWith("/api/register") ||
            path.endsWith("/api/login") ||
            path.endsWith("/api/health")
}

/** Typed API failure carrying the hub's status code and envelope message. */
class ApiException(val status: Int, override val message: String) : IOException(message)

/** Map a Retrofit [HttpException] to a friendlier [ApiException] with the hub message. */
fun HttpException.toApiException(): ApiException {
    val body = response()?.errorBody()?.string().orEmpty()
    val msg = runCatching {
        NexusJson.decodeFromString(ApiErrorEnvelope.serializer(), body).error?.message
    }.getOrNull() ?: message()
    return ApiException(code(), msg ?: "request failed")
}
