package com.nexus.data

import retrofit2.http.Body
import retrofit2.http.GET
import retrofit2.http.Header
import retrofit2.http.POST
import retrofit2.http.Query

/**
 * Typed Retrofit surface for nx-hub. Auth is attached automatically by the
 * [AuthInterceptor]; `register`/`login`/`health` are public. Streaming chat is not
 * exposed here — it is handled raw by [NexusApiClient.chatStream] so SSE deltas can
 * be parsed off the wire.
 */
interface NexusApi {

    @GET("api/health")
    suspend fun health(): Map<String, String>

    @POST("api/register")
    suspend fun register(@Body body: AuthRequest): AuthResponse

    @POST("api/login")
    suspend fun login(@Body body: AuthRequest): AuthResponse

    @GET("api/threads")
    suspend fun threads(): ThreadsResponse

    /** Pull-based catch-up: every event with `seq_id > since`, ascending. */
    @GET("api/events")
    suspend fun events(@Query("since") since: Long = 0): EventsResponse

    @POST("api/keys")
    suspend fun saveKey(@Body body: SaveKeyRequest): KeyDto

    @GET("api/billing/balance")
    suspend fun balance(): BalanceResponse

    /** Non-streaming chat completion. For token-by-token output use `chatStream`. */
    @POST("v1/chat/completions")
    suspend fun chat(@Body body: ChatRequest): ChatCompletionResponse

    /**
     * Idempotency escape hatch: some callers want to force a specific Authorization
     * header (e.g. during a login→token handoff) without touching the shared store.
     */
    @GET("api/billing/balance")
    suspend fun balanceWithToken(@Header("Authorization") bearer: String): BalanceResponse
}
