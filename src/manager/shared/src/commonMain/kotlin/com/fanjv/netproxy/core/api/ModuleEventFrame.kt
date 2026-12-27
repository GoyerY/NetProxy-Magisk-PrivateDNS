package com.fanjv.netproxy.core.api

import kotlinx.serialization.KSerializer
import kotlinx.serialization.serializer
import kotlin.reflect.KType
import kotlin.reflect.typeOf

class ModuleEventFrame(content: String, private val codec: ModuleApiCodec) {
    private var source: String? = content
    private val decoded = HashMap<KType, Result<Any?>>()

    inline fun <reified T> decode(): T = decode(typeOf<T>(), serializer<T>())

    // 固定 DTO 的大列表只保留解码结果；通用帧仍支持按不同类型读取。
    internal inline fun <reified T> decodeTopic(): T = decode(typeOf<T>(), serializer<T>(), singleType = true)

    @Suppress("UNCHECKED_CAST")
    fun <T> decode(type: KType, serializer: KSerializer<T>, singleType: Boolean = false): T = withModuleLock(decoded) {
        val result = decoded.getOrPut(type) { runCatching { codec.decode(checkNotNull(source), serializer) } }
        if (singleType) source = null
        result.getOrThrow() as T
    }
}

internal data class ModuleEventSnapshot(
    val generation: Long = 0,
    val frames: Map<String, ModuleEventFrame> = emptyMap(),
    val error: Throwable? = null,
)
