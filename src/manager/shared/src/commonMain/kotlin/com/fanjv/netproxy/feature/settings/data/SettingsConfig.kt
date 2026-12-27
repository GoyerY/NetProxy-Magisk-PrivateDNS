package com.fanjv.netproxy.feature.settings.data

import com.fanjv.netproxy.core.config.ConfigRepository
import com.fanjv.netproxy.feature.settings.model.ApiSettings
import com.fanjv.netproxy.feature.settings.model.DnsStrategy
import com.fanjv.netproxy.feature.settings.model.HostApi
import com.fanjv.netproxy.feature.settings.model.HostAutoStartConfig
import com.fanjv.netproxy.feature.settings.model.HostWifiConfig
import com.fanjv.netproxy.feature.settings.model.WifiPolicySettings
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

private val moduleJson = Json {
    encodeDefaults = true
    explicitNulls = false
}

internal const val DNS_CONFIG = "singbox/dns"

internal class DnsSettings(private val fields: JsonObject, private val revision: String) {
    val strategy = when (val value = fields["strategy"]?.jsonPrimitive?.contentOrNull) {
        null, "", "as_is" -> DnsStrategy.Default
        else -> DnsStrategy.entries.first { it.value == value }
    }

    suspend fun save(repository: ConfigRepository, selected: DnsStrategy): DnsSettings {
        val next = JsonObject(if (selected == DnsStrategy.Default) fields - "strategy"
            else fields + ("strategy" to JsonPrimitive(selected.value)))
        val content = JsonObject(mapOf("dns" to next)).toString()
        return DnsSettings(next, repository.apply(DNS_CONFIG, content, revision))
    }
}

internal suspend fun ConfigRepository.readDns(): DnsSettings = readSnapshot(DNS_CONFIG).let {
    val dns = moduleJson.parseToJsonElement(it.content).jsonObject["dns"]
    DnsSettings(if (dns == null || dns == JsonNull) JsonObject(emptyMap()) else dns.jsonObject, it.revision)
}

suspend fun ConfigRepository.readApi(): HostApi = readSnapshot("netproxy/api").let {
    val fields = moduleJson.parseToJsonElement(it.content).jsonObject["api"]?.jsonObject
    HostApi(fields ?: JsonObject(emptyMap()), it.revision)
}

suspend fun ConfigRepository.applyApi(previous: HostApi, value: ApiSettings): String =
    apply("netproxy/api", previous.content(value), previous.revision)

suspend fun ConfigRepository.readWifi(): HostWifiConfig = readSnapshot("netproxy/wifi").let {
    val content = moduleJson.parseToJsonElement(it.content).jsonObject
    (content["wifi"] as? JsonObject)?.let { wifi ->
        wifi.requireBoolean("enabled")
        wifi.requireBoolean("proxy_on_non_wifi")
    }
    moduleJson.decodeFromJsonElement<HostWifiConfig>(content).copy(revision = it.revision)
}

suspend fun ConfigRepository.readAutoStart(): HostAutoStartConfig = readSnapshot("netproxy/auto_start").let {
    val content = moduleJson.parseToJsonElement(it.content).jsonObject
    content.requireBoolean("auto_start")
    moduleJson.decodeFromJsonElement<HostAutoStartConfig>(content).copy(revision = it.revision)
}

private fun JsonObject.requireBoolean(key: String) {
    val value = get(key) ?: return
    // kotlinx.serialization 也接受引号布尔值，必须在类型解码前拒绝它们。
    require(value is JsonPrimitive && !value.isString && value.booleanOrNull != null) {
        "$key 必须为 JSON 布尔值"
    }
}

suspend fun ConfigRepository.applyWifi(wifi: WifiPolicySettings, revision: String): String =
    apply("netproxy/wifi", moduleJson.encodeToString(HostWifiConfig(wifi)), revision)

suspend fun ConfigRepository.applyAutoStart(enabled: Boolean, revision: String): String =
    apply("netproxy/auto_start", moduleJson.encodeToString(HostAutoStartConfig(enabled)), revision)
