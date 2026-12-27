package com.fanjv.netproxy.feature.kernel.editor

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonPrimitive
import com.fanjv.netproxy.core.editor.completion.CompletionItem
import com.fanjv.netproxy.core.editor.completion.CompletionItemKind
import com.fanjv.netproxy.core.editor.completion.CompletionProvider
import com.fanjv.netproxy.core.editor.completion.CompletionRequest
import com.fanjv.netproxy.core.editor.completion.CompletionResult
import com.fanjv.netproxy.core.editor.text.TextPosition
import com.fanjv.netproxy.core.editor.text.TextRange

data class SingBoxSchemaContextHelp(
    val path: String,
    val field: String?,
    val documentation: String?,
)

/** 使用应用内置 sing-box Schema 提供字段名、枚举值和约束说明，不访问网络。 */
class SingBoxSchemaCompletionProvider internal constructor(
    private val schema: SingBoxEditorSchema,
    private val text: SchemaText,
) : CompletionProvider {
    private val navigator by lazy(LazyThreadSafetyMode.SYNCHRONIZED) {
        SchemaNavigator(schema.root.getOrThrow(), schema.references, text)
    }

    override suspend fun complete(request: CompletionRequest): CompletionResult? =
        withContext(Dispatchers.Default) {
            ensureActive()
            val context =
                JsonCursorAnalyzer.analyze(request.text, request.caret) { ensureActive() }
                    ?: return@withContext null
            if (!request.explicit && !context.quoted && context.kind == CursorKind.Property) {
                return@withContext null
            }

            val items = when (context.kind) {
                CursorKind.Property -> propertyItems(context)
                CursorKind.Value -> valueItems(context)
            }
            ensureActive()
            if (items.isEmpty() ||
                (context.quoted && items.size == 1 && items.single().label == context.prefix)
            ) {
                return@withContext null
            }

            CompletionResult(
                replaceRange = TextRange(
                    offsetToPosition(request.text, context.replaceStart),
                    offsetToPosition(request.text, context.replaceEnd),
                ),
                items = items,
            )
        }

    suspend fun contextHelp(text: String, caret: TextPosition): SingBoxSchemaContextHelp? =
        withContext(Dispatchers.Default) {
            ensureActive()
            val context = JsonCursorAnalyzer.analyze(text, caret) { ensureActive() } ?: return@withContext null
            val result = when (context.kind) {
                CursorKind.Property -> {
                    val fields = navigator.properties(context.path, context.discriminators)
                    val field = fields[context.prefix] ?: fields.values
                        .filter { it.name.startsWith(context.prefix, ignoreCase = true) }
                        .singleOrNull()
                    SingBoxSchemaContextHelp(
                        path = context.path.toDisplayPath(),
                        field = field?.name,
                        documentation = field?.documentation,
                    )
                }

                CursorKind.Value -> {
                    val valueSchema = navigator.valueSchema(context.path, context.discriminators)
                    SingBoxSchemaContextHelp(
                        path = context.path.toDisplayPath(),
                        field = (context.path.lastOrNull() as? JsonPathSegment.Property)?.name,
                        documentation = valueSchema.documentation,
                    )
                }
            }
            ensureActive()
            result
        }

    private fun propertyItems(context: JsonCursorContext): List<CompletionItem> {
        val fields = navigator.properties(context.path, context.discriminators)
        return fields.values.asSequence()
            .filter { field -> field.name !in context.existingKeys }
            .filter { field -> field.name.contains(context.prefix, ignoreCase = true) }
            .sortedWith(
                compareByDescending<SchemaField> {
                    it.name.startsWith(
                        context.prefix,
                        ignoreCase = true
                    )
                }
                    .thenByDescending { it.required }
                    .thenBy { it.name },
            )
            .map { field ->
                CompletionItem(
                    label = field.name,
                    insertText = if (context.quoted) field.name else "${JsonPrimitive(field.name)}: ",
                    detail = buildString {
                        append(field.typeLabel)
                        if (field.required) append(" · ").append(text("schema_required"))
                    },
                    documentation = field.documentation,
                    kind = CompletionItemKind.Property,
                )
            }
            .toList()
    }

    private fun valueItems(context: JsonCursorContext): List<CompletionItem> {
        val valueSchema = navigator.valueSchema(context.path, context.discriminators)
        val valueItems = valueSchema.values.asSequence()
            .filter { value -> !context.quoted || value is JsonPrimitive && value.isString }
            .map { value ->
                val label = when {
                    value is JsonPrimitive && value.isString -> value.content
                    else -> value.toString()
                }
                value to label
            }
            .filter { (_, label) -> label.contains(context.prefix, ignoreCase = true) }
            .sortedWith(
                compareByDescending<Pair<JsonElement, String>> {
                    it.second.startsWith(context.prefix, ignoreCase = true)
                }.thenBy { it.second },
            )
            .map { (value, label) ->
                CompletionItem(
                    label = label,
                    insertText = if (context.quoted && value is JsonPrimitive && value.isString) {
                        value.content
                    } else {
                        value.toString()
                    },
                    detail = text.typeLabel(valueType(value)),
                    documentation = valueSchema.documentation,
                    kind = CompletionItemKind.Value,
                )
            }
            .toList()
        val templateItems = if (context.quoted) {
            emptyList()
        } else {
            valueSchema.templates.asSequence()
                .filter { it.label.contains(context.prefix, ignoreCase = true) }
                .map { template ->
                    CompletionItem(
                        label = template.label,
                        insertText = template.value.toString(),
                        detail = text("schema_fragment"),
                        documentation = template.documentation,
                        kind = CompletionItemKind.Keyword,
                    )
                }
                .toList()
        }
        return valueItems + templateItems
    }

}

private data class SchemaField(
    val name: String,
    val typeLabel: String,
    val required: Boolean,
    val documentation: String?,
)

private data class SchemaValue(
    val values: List<JsonElement>,
    val templates: List<SchemaTemplate>,
    val documentation: String?,
)

private data class SchemaTemplate(
    val label: String,
    val value: JsonObject,
    val documentation: String?,
)

/** 只解析本地 $ref；内置 Schema 不包含远程引用。 */
private class SchemaNavigator(
    private val root: JsonObject,
    private val references: SingBoxSchemaReferenceResolver,
    private val text: SchemaText,
) {
    fun properties(
        path: List<JsonPathSegment>,
        discriminators: Map<List<JsonPathSegment>, String>,
    ): Map<String, SchemaField> {
        val schemas = schemasAt(path, discriminators)
        val propertySchemas = linkedMapOf<String, MutableList<JsonObject>>()
        val required = linkedSetOf<String>()
        schemas.forEach { schema ->
            collectProperties(
                schema = schema,
                discriminator = discriminators[path],
                properties = propertySchemas,
                required = required,
            )
        }
        return propertySchemas.mapValues { (name, values) ->
            val schemas = values.distinct()
            SchemaField(
                name = name,
                typeLabel = schemaTypes(schemas).joinToString(" | ") { text.typeLabel(it) }
                    .ifBlank { text("schema_type_any") },
                required = name in required,
                documentation = combineDocumentation(
                    text.commonFieldDocumentation(name),
                    schemaDocumentation(schemas, name in required),
                ),
            )
        }
    }

    fun valueSchema(
        path: List<JsonPathSegment>,
        discriminators: Map<List<JsonPathSegment>, String>,
    ): SchemaValue {
        val schemas = schemasAt(path, discriminators)
        val values = linkedMapOf<String, JsonElement>()
        schemas.forEach { collectValues(it, values) }
        if (values.isEmpty() && "boolean" in schemaTypes(schemas)) {
            listOf(JsonPrimitive(true), JsonPrimitive(false)).forEach { values[it.toString()] = it }
        }
        return SchemaValue(
            values = values.values.toList(),
            templates = objectTemplates(schemas),
            documentation = combineDocumentation(
                (path.lastOrNull() as? JsonPathSegment.Property)?.name
                    ?.let { text.commonFieldDocumentation(it) },
                schemaDocumentation(schemas, required = false),
            ),
        )
    }

    private fun objectTemplates(schemas: List<JsonObject>): List<SchemaTemplate> {
        val templates = linkedMapOf<String, SchemaTemplate>()
        schemas.forEach { schema ->
            collectTemplateBranches(schema).forEach { branch ->
                val discriminator = discriminatorConst(branch) ?: return@forEach
                val (key, value) = discriminator
                val labelValue = if (value is JsonPrimitive && value.isString) {
                    value.content
                } else {
                    value.toString()
                }
                val template = SchemaTemplate(
                    label = "$labelValue $key",
                    value = JsonObject(mapOf(key to value)),
                    documentation = combineDocumentation(
                        text.commonFieldDocumentation(key),
                        schemaDocumentation(listOf(branch), required = false),
                    ),
                )
                templates[template.value.toString()] = template
            }
        }
        return templates.values.toList()
    }

    private fun collectTemplateBranches(
        schema: JsonObject,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ): List<JsonObject> {
        if (depth > MAX_SCHEMA_DEPTH) return emptyList()
        val branches = mutableListOf<JsonObject>()
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            branches += collectTemplateBranches(target, visitedRefs + ref, depth + 1)
        }
        listOf("oneOf", "anyOf").forEach { keyword ->
            schema[keyword]?.asArray()?.forEach { child ->
                child.asObject()?.let {
                    branches += collectTemplateBranches(it, visitedRefs, depth + 1)
                }
            }
        }
        if (branches.isEmpty() && discriminatorConst(schema) != null) branches += schema
        return branches
    }

    private fun discriminatorConst(
        schema: JsonObject,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ): Pair<String, JsonElement>? {
        if (depth > MAX_SCHEMA_DEPTH) return null
        val properties = schema["properties"]?.asObject()
        listOf("type", "action").forEach { key ->
            properties?.get(key)?.asObject()?.get("const")?.let { return key to it }
        }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            discriminatorConst(target, visitedRefs + ref, depth + 1)?.let { return it }
        }
        schema["allOf"]?.asArray()?.forEach { child ->
            child.asObject()?.let {
                discriminatorConst(it, visitedRefs, depth + 1)
            }?.let { return it }
        }
        return null
    }

    private fun schemasAt(
        path: List<JsonPathSegment>,
        discriminators: Map<List<JsonPathSegment>, String>,
    ): List<JsonObject> {
        var current = listOf(root)
        var traversed = emptyList<JsonPathSegment>()
        path.forEach { segment ->
            val discriminator = discriminators[traversed]
            current = when (segment) {
                is JsonPathSegment.Property -> current.flatMap {
                    propertySchemas(it, segment.name, discriminator)
                }

                is JsonPathSegment.Index -> current.flatMap { itemSchemas(it, discriminator) }
            }.distinct()
            traversed = traversed + segment
        }
        return current
    }

    private fun collectProperties(
        schema: JsonObject,
        discriminator: String?,
        properties: MutableMap<String, MutableList<JsonObject>>,
        required: MutableSet<String>,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ) {
        if (depth > MAX_SCHEMA_DEPTH) return
        schema["required"]?.asArray()?.forEach { required += it.jsonPrimitive.content }
        schema["properties"]?.asObject()?.forEach { (name, value) ->
            value.asObject()?.let { properties.getOrPut(name) { mutableListOf() } += it }
        }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            collectProperties(
                target,
                discriminator,
                properties,
                required,
                visitedRefs + ref,
                depth + 1
            )
        }
        schema["allOf"]?.asArray()?.forEach { child ->
            child.asObject()?.let {
                collectProperties(it, discriminator, properties, required, visitedRefs, depth + 1)
            }
        }
        selectedBranches(schema, discriminator).forEach {
            collectProperties(it, discriminator, properties, required, visitedRefs, depth + 1)
        }
    }

    private fun propertySchemas(
        schema: JsonObject,
        name: String,
        discriminator: String?,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ): List<JsonObject> {
        if (depth > MAX_SCHEMA_DEPTH) return emptyList()
        val result = mutableListOf<JsonObject>()
        schema["properties"]?.asObject()?.get(name)?.asObject()?.let(result::add)
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            result += propertySchemas(target, name, discriminator, visitedRefs + ref, depth + 1)
        }
        schema["allOf"]?.asArray()?.forEach { child ->
            child.asObject()?.let {
                result += propertySchemas(it, name, discriminator, visitedRefs, depth + 1)
            }
        }
        selectedBranches(schema, discriminator).forEach {
            result += propertySchemas(it, name, discriminator, visitedRefs, depth + 1)
        }
        return result
    }

    private fun itemSchemas(
        schema: JsonObject,
        discriminator: String?,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ): List<JsonObject> {
        if (depth > MAX_SCHEMA_DEPTH) return emptyList()
        val result = mutableListOf<JsonObject>()
        schema["items"]?.asObject()?.let(result::add)
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            result += itemSchemas(target, discriminator, visitedRefs + ref, depth + 1)
        }
        schema["allOf"]?.asArray()?.forEach { child ->
            child.asObject()?.let {
                result += itemSchemas(it, discriminator, visitedRefs, depth + 1)
            }
        }
        selectedBranches(schema, discriminator).forEach {
            result += itemSchemas(it, discriminator, visitedRefs, depth + 1)
        }
        return result
    }

    private fun collectValues(
        schema: JsonObject,
        values: MutableMap<String, JsonElement>,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ) {
        if (depth > MAX_SCHEMA_DEPTH) return
        schema["const"]?.let { values[it.toString()] = it }
        schema["enum"]?.asArray()?.forEach { values[it.toString()] = it }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            collectValues(target, values, visitedRefs + ref, depth + 1)
        }
        listOf("oneOf", "anyOf", "allOf").forEach { keyword ->
            schema[keyword]?.asArray()?.forEach { child ->
                child.asObject()?.let { collectValues(it, values, visitedRefs, depth + 1) }
            }
        }
    }

    private fun schemaTypes(schemas: List<JsonObject>): Set<String> {
        val result = linkedSetOf<String>()
        schemas.forEach { collectSchemaTypes(it, result) }
        return result
    }

    private fun collectSchemaTypes(
        schema: JsonObject,
        result: MutableSet<String>,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ) {
        if (depth > MAX_SCHEMA_DEPTH) return
        when (val type = schema["type"]) {
            is JsonPrimitive -> type.contentOrNull?.let { result += it }
            is JsonArray -> type.forEach {
                it.asPrimitive()?.contentOrNull?.let { raw -> result += raw }
            }

            else -> Unit
        }
        schema["const"]?.let { result += valueType(it) }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            collectSchemaTypes(target, result, visitedRefs + ref, depth + 1)
        }
        listOf("oneOf", "anyOf", "allOf").forEach { keyword ->
            schema[keyword]?.asArray()?.forEach { child ->
                child.asObject()?.let { collectSchemaTypes(it, result, visitedRefs, depth + 1) }
            }
        }
    }

    private fun schemaDocumentation(schemas: List<JsonObject>, required: Boolean): String? {
        val parts = linkedSetOf<String>()
        if (required) parts += text("schema_required_field")
        schemas.forEach { collectSchemaDocumentation(it, parts) }
        return parts.joinToString(" ").ifBlank { null }
    }

    private fun collectSchemaDocumentation(
        schema: JsonObject,
        parts: MutableSet<String>,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ) {
        if (depth > MAX_SCHEMA_DEPTH) return
        schema["description"]?.asPrimitive()?.contentOrNull?.takeIf(String::isNotBlank)
            ?.let(parts::add)
        schema["default"]?.let { parts += text("schema_default", it) }
        schema["enum"]?.asArray()?.takeIf { it.isNotEmpty() }?.let { values ->
            parts += text("schema_values", values.joinToString { valueLabel(it) })
        }
        schema["minimum"]?.let { parts += text("schema_minimum", it) }
        schema["maximum"]?.let { parts += text("schema_maximum", it) }
        schema["pattern"]?.asPrimitive()?.contentOrNull?.let { parts += text("schema_pattern", it) }
        schema["x-tag-reference"]?.asPrimitive()?.contentOrNull?.let { parts += text("schema_tag_reference", it) }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            collectSchemaDocumentation(target, parts, visitedRefs + ref, depth + 1)
        }
        listOf("oneOf", "anyOf", "allOf").forEach { keyword ->
            schema[keyword]?.asArray()?.forEach { child ->
                child.asObject()?.let {
                    collectSchemaDocumentation(it, parts, visitedRefs, depth + 1)
                }
            }
        }
    }

    private fun selectedBranches(schema: JsonObject, discriminator: String?): List<JsonObject> {
        val branches = (schema["oneOf"] ?: schema["anyOf"])
            ?.asArray()
            ?.mapNotNull(JsonElement::asObject)
            .orEmpty()
        if (branches.isEmpty() || discriminator == null) return branches
        return branches.filter { branch -> typeConst(branch) == discriminator }.ifEmpty { branches }
    }

    private fun typeConst(
        schema: JsonObject,
        visitedRefs: Set<String> = emptySet(),
        depth: Int = 0,
    ): String? {
        if (depth > MAX_SCHEMA_DEPTH) return null
        schema["properties"]?.asObject()?.get("type")?.asObject()
            ?.get("const")?.asPrimitive()?.contentOrNull?.let { return it }
        referencedSchema(schema, visitedRefs)?.let { (ref, target) ->
            typeConst(target, visitedRefs + ref, depth + 1)?.let { return it }
        }
        schema["allOf"]?.asArray()?.forEach { child ->
            child.asObject()?.let { typeConst(it, visitedRefs, depth + 1) }?.let { return it }
        }
        return null
    }

    private fun referencedSchema(
        schema: JsonObject,
        visitedRefs: Set<String>,
    ): Pair<String, JsonObject>? = references.referencedSchema(schema, visitedRefs)

    private companion object {
        const val MAX_SCHEMA_DEPTH = 32
    }
}

private fun valueType(value: JsonElement): String = when (value) {
    is JsonObject -> "object"
    is JsonArray -> "array"
    is JsonPrimitive -> when {
        value.isString -> "string"
        value.booleanOrNull != null -> "boolean"
        value.contentOrNull == "null" -> "null"
        else -> "number"
    }
}

private fun valueLabel(value: JsonElement): String =
    if (value is JsonPrimitive && value.isString) value.content else value.toString()

private fun List<JsonPathSegment>.toDisplayPath(): String = buildString {
    append('$')
    this@toDisplayPath.forEach { segment ->
        when (segment) {
            is JsonPathSegment.Property -> append('.').append(segment.name)
            is JsonPathSegment.Index -> append('[').append(segment.value).append(']')
        }
    }
}

private fun combineDocumentation(vararg values: String?): String? = values
    .filterNotNull()
    .map(String::trim)
    .filter(String::isNotEmpty)
    .distinct()
    .joinToString(" ")
    .ifBlank { null }

private fun SchemaText.commonFieldDocumentation(name: String): String? {
    val id = when (name) {
        "type" -> "schema_doc_type"
        "tag" -> "schema_doc_tag"
        "enabled" -> "schema_doc_enabled"
        "server" -> "schema_doc_server"
        "server_port" -> "schema_doc_server_port"
        "listen" -> "schema_doc_listen"
        "listen_port" -> "schema_doc_listen_port"
        "outbound" -> "schema_doc_outbound"
        "default_domain_resolver" -> "schema_doc_resolver"
        "rule_set" -> "schema_doc_rule_set"
        "rules" -> "schema_doc_rules"
        "action" -> "schema_doc_action"
        "servers" -> "schema_doc_servers"
        "url" -> "schema_doc_url"
        "interval" -> "schema_doc_interval"
        "path" -> "schema_doc_path"
        "initial_path" -> "schema_doc_initial_path"
        "http_client" -> "schema_doc_http_client"
        "secret" -> "schema_doc_secret"
        else -> return null
    }
    return invoke(id)
}

private fun JsonElement.asObject(): JsonObject? = this as? JsonObject
private fun JsonElement.asArray(): JsonArray? = this as? JsonArray
private fun JsonElement.asPrimitive(): JsonPrimitive? = this as? JsonPrimitive

private fun offsetToPosition(text: String, rawOffset: Int): TextPosition {
    val position = sourcePositionAt(text, rawOffset)
    return TextPosition(position.line - 1, position.column - 1)
}
