package com.fanjv.netproxy.feature.kernel.editor

import kotlinx.serialization.json.jsonPrimitive
import com.fanjv.netproxy.core.editor.text.TextPosition

internal enum class CursorKind { Property, Value }

internal sealed interface JsonPathSegment {
    data class Property(val name: String) : JsonPathSegment
    data class Index(val value: Int) : JsonPathSegment
}

internal data class JsonCursorContext(
    val kind: CursorKind,
    val path: List<JsonPathSegment>,
    val prefix: String,
    val replaceStart: Int,
    val replaceEnd: Int,
    val quoted: Boolean,
    val existingKeys: Set<String>,
    val discriminators: Map<List<JsonPathSegment>, String>,
)

/** 容忍光标处未闭合字符串和未完成值的轻量 JSON 状态机。 */
internal object JsonCursorAnalyzer {
    fun analyze(text: String, caret: TextPosition, checkCancellation: () -> Unit): JsonCursorContext? {
        val caretOffset = positionToOffset(text, caret)
        val stack = mutableListOf<JsonFrame>()
        val discriminators = linkedMapOf<List<JsonPathSegment>, String>()
        var index = 0

        while (index < caretOffset) {
            checkCancellation()
            val char = text[index]
            if (char.isWhitespace()) {
                index++
                continue
            }

            if (char == '"') {
                val contentStart = index + 1
                var cursor = contentStart
                var escaped = false
                while (cursor < text.length) {
                    if (cursor and 1023 == 0) checkCancellation()
                    val ch = text[cursor]
                    if (!escaped && ch == '"' || ch == '\n' || ch == '\r') break
                    escaped = !escaped && ch == '\\'
                    cursor++
                }
                if (cursor >= caretOffset) {
                    // 前缀决定候选，闭合字符串替换整个内容，未闭合时只替换到光标。
                    return stringContext(
                        stack = stack,
                        rawPrefix = text.substring(contentStart, caretOffset),
                        contentStart = contentStart,
                        replaceEnd = if (text.getOrNull(cursor) == '"') cursor else caretOffset,
                        discriminators = discriminators,
                    )
                }
                if (text.getOrNull(cursor) != '"') return null

                val value = decodeLooseJsonString(text.substring(contentStart, cursor))
                consumeString(stack.lastOrNull(), value, discriminators)
                index = cursor + 1
                continue
            }

            when (char) {
                '{' -> {
                    val path = nextValuePath(stack.lastOrNull()) ?: emptyList()
                    consumeContainerStart(stack.lastOrNull())
                    stack += ObjectFrame(path)
                    index++
                }

                '[' -> {
                    val path = nextValuePath(stack.lastOrNull()) ?: emptyList()
                    consumeContainerStart(stack.lastOrNull())
                    stack += ArrayFrame(path)
                    index++
                }

                '}' -> {
                    if (stack.lastOrNull() !is ObjectFrame) return null
                    stack.removeAt(stack.lastIndex)
                    index++
                }

                ']' -> {
                    if (stack.lastOrNull() !is ArrayFrame) return null
                    stack.removeAt(stack.lastIndex)
                    index++
                }

                ':' -> {
                    val frame = stack.lastOrNull() as? ObjectFrame ?: return null
                    if (frame.state != ObjectState.Colon) return null
                    frame.state = ObjectState.Value
                    index++
                }

                ',' -> {
                    when (val frame = stack.lastOrNull()) {
                        is ObjectFrame -> {
                            if (frame.state != ObjectState.Comma) return null
                            frame.state = ObjectState.Key
                        }

                        is ArrayFrame -> {
                            if (frame.state != ArrayState.Comma) return null
                            frame.state = ArrayState.Value
                        }

                        null -> return null
                    }
                    index++
                }

                else -> {
                    val frame = stack.lastOrNull()
                    if (!isExpectingValue(frame)) return null
                    val tokenStart = index
                    while (index < caretOffset && !text[index].isJsonDelimiter()) index++
                    if (index == caretOffset) {
                        val path = nextValuePath(frame) ?: return null
                        return JsonCursorContext(
                            kind = CursorKind.Value,
                            path = path,
                            prefix = text.substring(tokenStart, caretOffset),
                            replaceStart = tokenStart,
                            replaceEnd = caretOffset,
                            quoted = false,
                            existingKeys = emptySet(),
                            discriminators = discriminators.toMap(),
                        )
                    }
                    consumePrimitive(frame)
                }
            }
        }

        return when (val frame = stack.lastOrNull()) {
            is ObjectFrame -> when (frame.state) {
                ObjectState.Key -> JsonCursorContext(
                    kind = CursorKind.Property,
                    path = frame.path,
                    prefix = "",
                    replaceStart = caretOffset,
                    replaceEnd = caretOffset,
                    quoted = false,
                    existingKeys = frame.keys.toSet(),
                    discriminators = discriminators.toMap(),
                )

                ObjectState.Value -> valueContext(frame, caretOffset, discriminators)
                else -> null
            }

            is ArrayFrame -> if (frame.state == ArrayState.Value) {
                JsonCursorContext(
                    kind = CursorKind.Value,
                    path = frame.path + JsonPathSegment.Index(frame.index),
                    prefix = "",
                    replaceStart = caretOffset,
                    replaceEnd = caretOffset,
                    quoted = false,
                    existingKeys = emptySet(),
                    discriminators = discriminators.toMap(),
                )
            } else {
                null
            }

            null -> null
        }
    }

    private fun stringContext(
        stack: List<JsonFrame>,
        rawPrefix: String,
        contentStart: Int,
        replaceEnd: Int,
        discriminators: Map<List<JsonPathSegment>, String>,
    ): JsonCursorContext? = when (val frame = stack.lastOrNull()) {
        is ObjectFrame -> when (frame.state) {
            ObjectState.Key -> JsonCursorContext(
                kind = CursorKind.Property,
                path = frame.path,
                prefix = decodeLooseJsonString(rawPrefix),
                replaceStart = contentStart,
                replaceEnd = replaceEnd,
                quoted = true,
                existingKeys = frame.keys.toSet(),
                discriminators = discriminators.toMap(),
            )

            ObjectState.Value -> valueContext(
                frame = frame,
                caretOffset = replaceEnd,
                discriminators = discriminators,
                prefix = decodeLooseJsonString(rawPrefix),
                replaceStart = contentStart,
                quoted = true,
            )

            else -> null
        }

        is ArrayFrame -> if (frame.state == ArrayState.Value) {
            JsonCursorContext(
                kind = CursorKind.Value,
                path = frame.path + JsonPathSegment.Index(frame.index),
                prefix = decodeLooseJsonString(rawPrefix),
                replaceStart = contentStart,
                replaceEnd = replaceEnd,
                quoted = true,
                existingKeys = emptySet(),
                discriminators = discriminators.toMap(),
            )
        } else {
            null
        }

        null -> null
    }

    private fun valueContext(
        frame: ObjectFrame,
        caretOffset: Int,
        discriminators: Map<List<JsonPathSegment>, String>,
        prefix: String = "",
        replaceStart: Int = caretOffset,
        quoted: Boolean = false,
    ): JsonCursorContext? {
        val key = frame.pendingKey ?: return null
        return JsonCursorContext(
            kind = CursorKind.Value,
            path = frame.path + JsonPathSegment.Property(key),
            prefix = prefix,
            replaceStart = replaceStart,
            replaceEnd = caretOffset,
            quoted = quoted,
            existingKeys = emptySet(),
            discriminators = discriminators.toMap(),
        )
    }

    private fun consumeString(
        frame: JsonFrame?,
        value: String,
        discriminators: MutableMap<List<JsonPathSegment>, String>,
    ) {
        when (frame) {
            is ObjectFrame -> when (frame.state) {
                ObjectState.Key -> {
                    frame.pendingKey = value
                    frame.keys += value
                    frame.state = ObjectState.Colon
                }

                ObjectState.Value -> {
                    if (frame.pendingKey == "type") discriminators[frame.path] = value
                    finishObjectValue(frame)
                }

                else -> Unit
            }

            is ArrayFrame -> if (frame.state == ArrayState.Value) finishArrayValue(frame)
            null -> Unit
        }
    }

    private fun consumeContainerStart(frame: JsonFrame?) {
        when (frame) {
            is ObjectFrame -> if (frame.state == ObjectState.Value) finishObjectValue(frame)
            is ArrayFrame -> if (frame.state == ArrayState.Value) finishArrayValue(frame)
            null -> Unit
        }
    }

    private fun consumePrimitive(frame: JsonFrame?) {
        when (frame) {
            is ObjectFrame -> finishObjectValue(frame)
            is ArrayFrame -> finishArrayValue(frame)
            null -> Unit
        }
    }

    private fun finishObjectValue(frame: ObjectFrame) {
        frame.pendingKey = null
        frame.state = ObjectState.Comma
    }

    private fun finishArrayValue(frame: ArrayFrame) {
        frame.index++
        frame.state = ArrayState.Comma
    }

    private fun nextValuePath(frame: JsonFrame?): List<JsonPathSegment>? = when (frame) {
        is ObjectFrame -> frame.pendingKey?.let { frame.path + JsonPathSegment.Property(it) }
        is ArrayFrame -> frame.path + JsonPathSegment.Index(frame.index)
        null -> emptyList()
    }

    private fun isExpectingValue(frame: JsonFrame?): Boolean = when (frame) {
        is ObjectFrame -> frame.state == ObjectState.Value
        is ArrayFrame -> frame.state == ArrayState.Value
        null -> true
    }
}

private sealed class JsonFrame(open val path: List<JsonPathSegment>)

private class ObjectFrame(
    override val path: List<JsonPathSegment>,
    var state: ObjectState = ObjectState.Key,
    var pendingKey: String? = null,
    val keys: MutableSet<String> = linkedSetOf(),
) : JsonFrame(path)

private class ArrayFrame(
    override val path: List<JsonPathSegment>,
    var state: ArrayState = ArrayState.Value,
    var index: Int = 0,
) : JsonFrame(path)

private enum class ObjectState { Key, Colon, Value, Comma }
private enum class ArrayState { Value, Comma }

private fun Char.isJsonDelimiter(): Boolean =
    isWhitespace() || this == ',' || this == '}' || this == ']'

private fun decodeLooseJsonString(raw: String): String = runCatching {
    singBoxSchemaJson.parseToJsonElement("\"$raw\"").jsonPrimitive.content
}.getOrElse {
    raw.replace("\\\"", "\"").replace("\\\\", "\\")
}

private fun positionToOffset(text: String, position: TextPosition): Int {
    val targetLine = position.line.coerceAtLeast(0)
    var line = 0
    var lineStart = 0
    var index = 0
    while (index < text.length && line < targetLine) {
        if (text[index] == '\n') {
            line++
            lineStart = index + 1
        }
        index++
    }
    val lineEnd = text.indexOf('\n', lineStart).let { if (it < 0) text.length else it }
    return (lineStart + position.column.coerceAtLeast(0)).coerceAtMost(lineEnd)
}
