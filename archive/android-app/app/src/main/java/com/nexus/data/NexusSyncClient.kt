package com.nexus.data

import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.JsonArray
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import kotlin.math.min
import kotlin.random.Random

/** Live connection state, mirroring the web `ConnectionStatus`. */
enum class ConnectionStatus { IDLE, CONNECTING, OPEN, RECONNECTING, CLOSED }

/**
 * WebSocket sync client — the Android mirror of web `syncClient.ts`.
 *
 * Lifecycle: open `/ws` → send `{last_seq_id}` → the hub replays `sync_events`
 * `n+1..head` then streams live deltas. Every event is normalised, persisted to Room
 * (messages) or folded into live state (tool calls, sub-agent deltas, status), and
 * advances the durable watermark. On drop we reconnect with capped exponential
 * backoff + jitter and replay from the watermark, so no event is lost across hub
 * restarts. The replay frame may arrive as a JSON array (batch) or as single events.
 */
class NexusSyncClient(
    private val config: NexusConfig,
    private val okHttp: OkHttpClient,
    private val repo: SyncRepository,
    private val session: SessionStore,
    private val maxBackoffMs: Long = 15_000,
    private val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.IO),
) {
    private val _status = MutableStateFlow(ConnectionStatus.IDLE)
    val status: StateFlow<ConnectionStatus> = _status.asStateFlow()

    private val _lastSeqId = MutableStateFlow(0L)
    /** Highest seq_id applied locally. */
    val lastSeqId: StateFlow<Long> = _lastSeqId.asStateFlow()

    private val _subAgents = MutableStateFlow<Map<String, SubAgentState>>(emptyMap())
    /** nodeId -> latest accumulated sub-agent state. */
    val subAgents: StateFlow<Map<String, SubAgentState>> = _subAgents.asStateFlow()

    private val _threadStatus = MutableStateFlow<Map<String, StatusPayload>>(emptyMap())
    /** threadId -> latest thread status. */
    val threadStatus: StateFlow<Map<String, StatusPayload>> = _threadStatus.asStateFlow()

    private val _toolCalls = MutableStateFlow<List<ToolCallPayload>>(emptyList())
    /** Most recent tool calls, newest first (capped at 100). */
    val toolCalls: StateFlow<List<ToolCallPayload>> = _toolCalls.asStateFlow()

    @Volatile
    private var ws: WebSocket? = null

    @Volatile
    private var manualClose = false

    @Volatile
    private var attempt = 0

    private val connectLock = Mutex()

    /** Reactive message log for a thread, straight from Room. */
    fun messages(threadId: String): Flow<List<MessageEntity>> = repo.observeMessages(threadId)

    /** Reactive thread list. */
    fun threads(): Flow<List<ThreadEntity>> = repo.observeThreads()

    /** Open (or re-open) the sync socket. Safe to call again after [close]. */
    fun open() {
        manualClose = false
        scope.launch {
            _lastSeqId.value = repo.lastSeqId()
            connect()
        }
    }

    /** Close the socket and stop reconnecting. */
    fun close() {
        manualClose = true
        _status.value = ConnectionStatus.CLOSED
        ws?.close(NORMAL_CLOSURE, "client-close")
        ws = null
    }

    /** Fully tear down (also cancels the internal scope). Call on sign-out. */
    fun shutdown() {
        close()
        scope.cancel()
    }

    /** Record a locally-sent message immediately (optimistic echo). */
    fun echoLocalMessage(id: String, threadId: String, role: String, content: String) {
        scope.launch { repo.echoLocalMessage(id, threadId, role, content) }
    }

    fun markMessageFailed(id: String) {
        scope.launch { repo.markMessageFailed(id) }
    }

    private suspend fun connect() = connectLock.withLock {
        if (manualClose) return@withLock
        val lastSeq = repo.lastSeqId()
        _lastSeqId.update { if (lastSeq > it) lastSeq else it }

        val url = buildString {
            append(config.wsUrl)
            session.token()?.takeIf { it.isNotEmpty() }?.let { append("?token=").append(it) }
        }
        _status.value = if (attempt == 0) ConnectionStatus.CONNECTING else ConnectionStatus.RECONNECTING

        val request = Request.Builder().url(url).build()
        ws = okHttp.newWebSocket(request, Listener(lastSeq))
    }

    private fun scheduleReconnect() {
        if (manualClose) return
        _status.value = ConnectionStatus.RECONNECTING
        val backoff = min(maxBackoffMs.toDouble(), 500.0 * (1 shl min(attempt, 16)))
        val jitter = Random.nextDouble() * 0.3 * backoff
        attempt += 1
        scope.launch {
            kotlinx.coroutines.delay((backoff + jitter).toLong())
            connect()
        }
    }

    // ---- event application (mirrors web apply/*) ---------------------------

    private suspend fun apply(ev: SyncEvent) {
        when (ev.kind) {
            SyncEventKind.MESSAGE -> {
                repo.applyMessage(ev)
                bumpSeqFlow(ev.seqId)
            }
            SyncEventKind.SUBAGENT_DELTA -> {
                applySubAgent(ev.asSubAgentDelta(), ev.createdAt)
                bumpSeq(ev.seqId)
            }
            SyncEventKind.STATUS -> {
                applyStatus(ev.asStatus())
                bumpSeq(ev.seqId)
            }
            SyncEventKind.TOOL_CALL -> {
                applyToolCall(ev.asToolCall())
                bumpSeq(ev.seqId)
            }
        }
    }

    private suspend fun bumpSeq(seqId: Long) {
        if (seqId <= 0) return
        repo.setLastSeqId(seqId)
        bumpSeqFlow(seqId)
    }

    private fun bumpSeqFlow(seqId: Long) {
        if (seqId <= 0) return
        _lastSeqId.update { if (seqId > it) seqId else it }
    }

    private fun applySubAgent(p: SubAgentDeltaPayload, at: Long) {
        _subAgents.update { current ->
            val prev = current[p.nodeId]
            val output = (prev?.output ?: "") + (p.delta ?: "")
            current + (p.nodeId to SubAgentState(base = p, output = output, updatedAt = at))
        }
    }

    private fun applyStatus(p: StatusPayload) {
        _threadStatus.update { it + (p.threadId to p) }
    }

    private fun applyToolCall(p: ToolCallPayload) {
        _toolCalls.update { list ->
            // Merge by id (start → ok/error), newest first, capped at 100.
            (listOf(p) + list.filter { it.id != p.id }).take(100)
        }
    }

    private fun onFrame(text: String) {
        val parsed = runCatching { NexusJson.parseToJsonElement(text) }.getOrNull() ?: return
        val frames = if (parsed is JsonArray) parsed else listOf(parsed)
        scope.launch {
            for (f in frames) {
                normalizeEvent(f)?.let { apply(it) }
            }
        }
    }

    private inner class Listener(private val lastSeq: Long) : WebSocketListener() {
        override fun onOpen(webSocket: WebSocket, response: Response) {
            attempt = 0
            _status.value = ConnectionStatus.OPEN
            webSocket.send(HelloFrame(lastSeq).encode())
        }

        override fun onMessage(webSocket: WebSocket, text: String) = onFrame(text)

        override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
            ws = null
            if (!manualClose) scheduleReconnect()
        }

        override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
            webSocket.close(NORMAL_CLOSURE, null)
        }

        override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
            ws = null
            if (manualClose) {
                _status.value = ConnectionStatus.CLOSED
            } else {
                scheduleReconnect()
            }
        }
    }

    private companion object {
        const val NORMAL_CLOSURE = 1000
    }
}
