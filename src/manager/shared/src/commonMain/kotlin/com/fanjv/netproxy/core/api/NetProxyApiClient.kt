package com.fanjv.netproxy.core.api

import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*
import kotlinx.serialization.KSerializer
import kotlinx.serialization.serializer
import kotlinx.serialization.json.*

data class ModuleApiResponse(val code: String, val message: String, val data: JsonElement)
data class ModuleEvent(val name: String, val content: String)

class ModuleApiException(
    val resultCode: String,
    override val message: String,
    val data: JsonElement = JsonObject(emptyMap()),
) : IllegalStateException(message) {
    val persisted: Boolean get() = ((data as? JsonObject)?.get("persisted") as? JsonPrimitive)?.let { !it.isString && it.booleanOrNull == true } == true
}

// 给 SSE 首帧一次机会，超时仍走原有 REST 读取。
internal const val FIRST_FRAME_GRACE_MS = 200L
internal const val RESPONSE_LIMIT = 8 * 1024 * 1024
internal const val ICON_LIMIT = 256 * 1024
internal const val DIAGNOSTIC_LIMIT = 64 * 1024 * 1024
internal fun eventQuery(topics: Set<String>) = mapOf("topics" to topics.sorted().joinToString(","))

private val eventNames = setOf("status", "traffic", "groups", "subscriptions", "connections")

fun moduleRequestTimeout(path: String, mutation: Boolean): Int = when {
    path == "/info" -> 5_000
    path == "/apps" -> 60_000
    !mutation -> 30_000
    path == "/catalog/update" || path.startsWith("/catalog/groups") -> 615_000
    else -> 135_000
}

interface ModuleApiTransport {
    suspend fun reconnect(candidate: ApiConnection): ModuleApiResponse
    suspend fun <T> request(method: String, path: String, body: JsonObject?, query: Map<String, String>, mutation: Boolean,
        decode: (Int, ModuleResponseBody) -> T): T
    suspend fun download(path: String, query: Map<String, String>, destination: ModuleDownloadTarget)
    suspend fun image(path: String): ByteArray
    suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit)
}

@OptIn(ExperimentalCoroutinesApi::class)
class NetProxyApiClient(
    private val transport: ModuleApiTransport,
    private val eventScope: CoroutineScope = CoroutineScope(SupervisorJob() + moduleRequestDispatcher),
) {
    val json get() = moduleJson
    private val interests = HashMap<String, Int>()
    private val topics = MutableStateFlow<Set<String>>(emptySet())
    private val connectionGeneration = MutableStateFlow(0L)
    private val snapshots = combine(topics, connectionGeneration, ::Pair).flatMapLatest { (active, generation) ->
        if (active.isEmpty()) emptyFlow() else channelFlow {
            var wait = 1000L
            while (isActive) {
                send(ModuleEvent("reset", ""))
                try {
                    transport.watch(active) { send(it); wait = 1000L }
                } catch (error: CancellationException) { throw error }
                catch (_: Exception) { }
                send(ModuleEvent("", ""))
                delay(wait)
                wait = (wait * 2).coerceAtMost(15_000L)
            }
        }.buffer(1).scan(ModuleEventSnapshot(generation)) { previous, event ->
            when {
                event.name == "reset" -> ModuleEventSnapshot(generation)
                event.name.isEmpty() -> ModuleEventSnapshot(generation, error = ModuleApiException("api.disconnected", "模块事件连接已断开"))
                else -> previous.copy(frames = previous.frames + (event.name to ModuleEventFrame(event.content, moduleCodec)))
            }
        }
    }.buffer(0).onCompletion {
        // 真正停止共享流后才释放本次前台会话的主题并丢弃快照。
        withModuleLock(interests) { topics.value = interests.keys.toSet() }
    }.stateIn(eventScope, SharingStarted.WhileSubscribed(2_000, 0), ModuleEventSnapshot())

    fun observe(names: Set<String>): Flow<Result<Map<String, ModuleEventFrame>>> = flow {
        require(names.isNotEmpty() && eventNames.containsAll(names))
        updateInterests(names, 1)
        try {
            snapshots.distinctUntilChanged { before, after ->
                before.generation == after.generation && before.error === after.error &&
                    names.all { before.frames[it] === after.frames[it] }
            }.collect { snapshot ->
                // 切换连接后 stateIn 可能还在重放上一代的最后一帧。
                if (snapshot.generation != connectionGeneration.value) return@collect
                val failure = snapshot.error
                if (failure != null) emit(Result.failure(failure))
                else if (names.all { snapshot.frames.containsKey(it) }) emit(Result.success(names.associateWith { snapshot.frames.getValue(it) }))
            }
        } finally { updateInterests(names, -1) }
    }

    private fun updateInterests(names: Set<String>, change: Int) = withModuleLock(interests) {
        names.forEach { topic ->
            val count = (interests[topic] ?: 0) + change
            if (count == 0) interests.remove(topic) else interests[topic] = count
        }
        if (change > 0) topics.value = topics.value + interests.keys
        // 请求明细只在页面可见时订阅，不随仪表盘常驻。
        else if ("connections" in names && "connections" !in interests) topics.value = topics.value - "connections"
    }

    internal inline fun <reified T> observeTopic(name: String, path: String, fresh: Boolean = false): Flow<Result<T>> {
        // 重新确认前台状态时，只忽略恢复前已缓存的那一帧，内容相同的新通知仍然有效。
        var replay = if (fresh) snapshots.value.frames[name] else null
        return observe(setOf(name)).mapNotNull { result ->
            val frame = result.getOrNull()?.get(name)
            val skip = frame != null && frame === replay
            replay = null
            if (skip) return@mapNotNull null
            val decoded = result.mapCatching { it.getValue(name).decodeTopic<T>() }
            if ((decoded.exceptionOrNull() as? ModuleApiException)?.resultCode != "api.event_too_large") decoded
            else try {
                Result.success(read<T>(path))
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) { Result.failure(e) }
        }.flowOn(eventScope.coroutineContext.minusKey(Job)).buffer(0)
    }

    suspend fun get(path: String, query: Map<String, String> = emptyMap()) = request("GET", path, query = query)
    suspend fun reconnect(candidate: ApiConnection): ModuleApiResponse {
        val info = transport.reconnect(candidate)
        connectionGeneration.update { it + 1 }
        return info
    }
    suspend fun post(path: String, body: JsonObject = JsonObject(emptyMap()), mutation: Boolean = true,
        query: Map<String, String> = emptyMap()) = request("POST", path, body, query, mutation)
    suspend fun put(path: String, body: JsonObject, query: Map<String, String> = emptyMap()) = request("PUT", path, body, query, true)
    suspend fun patch(path: String, body: JsonObject) = request("PATCH", path, body, mutation = true)
    suspend fun delete(path: String, query: Map<String, String> = emptyMap()) = request("DELETE", path, query = query, mutation = true)
    suspend inline fun <reified T> read(path: String, query: Map<String, String> = emptyMap()): T =
        typed("GET", path, null, query, serializer<T>())

    internal suspend inline fun <reified T> postTyped(path: String, body: JsonObject): T =
        typed("POST", path, body, emptyMap(), serializer<T>())

    @PublishedApi
    internal suspend fun <T> typed(method: String, path: String, body: JsonObject?, query: Map<String, String>, serializer: KSerializer<T>): T =
        request(method, path, body, query, mutation = method != "GET") { status, input -> moduleCodec.decode(status, input, serializer) }
    suspend fun download(path: String, query: Map<String, String>, destination: ModuleDownloadTarget) = transport.download(path, query, destination)
    suspend fun image(path: String) = transport.image(path)

    private suspend fun request(method: String, path: String, body: JsonObject? = null,
        query: Map<String, String> = emptyMap(), mutation: Boolean = false): ModuleApiResponse {
        return request(method, path, body, query, mutation) { status, input -> moduleCodec.decode(status, input) }
    }

    private suspend fun <T> request(method: String, path: String, body: JsonObject? = null,
        query: Map<String, String> = emptyMap(), mutation: Boolean = false, decode: (Int, ModuleResponseBody) -> T): T {
        currentCoroutineContext().ensureActive()
        return withContext(if (mutation) NonCancellable + moduleRequestDispatcher else moduleRequestDispatcher) {
            transport.request(method, path, body, query, mutation, decode)
        }
    }
}
