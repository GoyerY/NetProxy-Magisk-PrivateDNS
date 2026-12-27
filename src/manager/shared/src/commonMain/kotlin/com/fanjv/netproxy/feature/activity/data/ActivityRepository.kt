package com.fanjv.netproxy.feature.activity.data

import com.fanjv.netproxy.core.api.NetProxyApiClient
import com.fanjv.netproxy.core.api.encodeModulePathSegment
import com.fanjv.netproxy.core.config.ConfigRepository
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class Connection(
    val id: String,
    val network: String,
    val inbound: String,
    val source: String,
    val destination: String,
    val domain: String,
    val protocol: String,
    val app: String,
    val rule: String,
    val outbound: String,
    @SerialName("outbound_type") val outboundType: String,
    val chain: List<String>,
    @SerialName("started_at_ms") val started: Long,
    @SerialName("closed_at_ms") val closed: Long,
    val upload: Long,
    val download: Long,
    @SerialName("upload_rate") val uploadRate: Long,
    @SerialName("download_rate") val downloadRate: Long,
) {
    val target get() = domain.ifBlank { destination }
    // 内核从最终出站开始记录，详情按请求实际经过的顺序展示。
    val routeChain get() = if (chain.size > 1) chain.asReversed().joinToString(" → ") else ""
    fun matches(query: String) = query.isBlank() ||
        domain.contains(query, true) || destination.contains(query, true) || source.contains(query, true) ||
        app.contains(query, true) || network.contains(query, true) || protocol.contains(query, true) ||
        inbound.contains(query, true) || rule.contains(query, true) || outbound.contains(query, true) ||
        outboundType.contains(query, true) ||
        chain.indices.any { chain[it].contains(query, true) }
}

@Serializable
internal data class Connections(val online: Boolean, val total: Int, val items: List<Connection>)

@Serializable
internal data class Traffic(val upload: Long, val download: Long, val name: String = "") {
    val sum get() = upload + download
}

@Serializable
internal data class Usage(
    val enabled: Boolean,
    val online: Boolean,
    val start: String,
    val end: String,
    val earlier: Boolean,
    val total: Traffic,
    val direct: Traffic,
    val bars: List<Traffic>,
    val apps: List<Traffic>,
    val domains: List<Traffic>,
    val nodes: List<Traffic>,
) {
    val range get() = if (start == end) start else "$start ~ $end"
    val proxyBytes get() = total.sum - direct.sum

    fun ranking(dimension: Dimension) = when (dimension) {
        Dimension.App -> apps
        Dimension.Domain -> domains
        Dimension.Node -> nodes
    }
}

internal enum class Dimension(val key: String) { App("app"), Domain("domain"), Node("node") }

internal data class UsageQuery(
    val period: Int = 0,
    val offset: Int = 0,
    val filter: Pair<Dimension, String>? = null,
) {
    fun parameters() = buildMap {
        put("period", listOf("day", "week", "month")[period])
        put("offset", offset.toString())
        filter?.let { (dimension, value) ->
            put("dimension", dimension.key)
            put("value", value)
        }
    }
}

internal class ActivityRepository(private val api: NetProxyApiClient, private val config: ConfigRepository) {
    val connections = api.observeTopic<Connections>("connections", "/connections")

    suspend fun disconnect(id: String?) {
        require(id == null || id.isNotBlank())
        api.delete(if (id == null) "/connections" else "/connections/" + encodeModulePathSegment(id))
    }

    suspend fun usage(query: UsageQuery) = api.read<Usage>("/traffic/usage", query.parameters())

    suspend fun record(enabled: Boolean) {
        val target = "netproxy/traffic_statistics"
        val snapshot = config.readSnapshot(target)
        config.apply(target, buildJsonObject { put("traffic_statistics", enabled) }.toString(), snapshot.revision)
    }

    suspend fun clear() { api.delete("/traffic/usage") }
}
