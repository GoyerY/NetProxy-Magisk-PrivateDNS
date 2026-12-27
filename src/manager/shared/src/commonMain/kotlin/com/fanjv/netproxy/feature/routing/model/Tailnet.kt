package com.fanjv.netproxy.feature.routing.model

import kotlinx.serialization.json.*

// 只管理成套的原生条目。用户自行配置的端点、额外参数或同名标签不参与开关操作。
internal class Tailnet(private val config: NativeRules) {
    private val root = config.root
    private val dns = root["dns"]?.jsonObject
    private val endpoints = root.entriesOf("endpoints")
    private val servers = dns.entriesOf("servers")
    private val queries = dns.entriesOf("rules")
    private val owned = endpoints.filter { it.jsonObject["tag"] == tag }
    val enabled = owned.isNotEmpty()
    private val active = owned.singleOrNull()?.jsonObject
    val acceptRoutes = active?.get("accept_routes") == JsonPrimitive(true)
    val hostname = (active?.get("hostname") as? JsonPrimitive)?.contentOrNull.orEmpty()
    val controlUrl = (active?.get("control_url") as? JsonPrimitive)?.contentOrNull.orEmpty()
    val editable = dns != null && servers.isNotEmpty() &&
        root.entriesOf("outbounds").none { it.jsonObject["tag"] == tag } &&
        endpoints.none { it.jsonObject["type"] == JsonPrimitive("tailscale") && it.jsonObject["tag"] != tag } &&
        validHostname(hostname) && validControlUrl(controlUrl) && owned == ifEnabled(endpoint(acceptRoutes, hostname, controlUrl)) &&
        servers.filter { it.jsonObject["tag"] == dnsTag } == ifEnabled(resolver) &&
        config.rules.filter { it == incoming || it == traffic } == ifEnabled(incoming, traffic) &&
        queries.filter { it == lookup } == ifEnabled(lookup)

    private fun ifEnabled(vararg items: JsonObject) = if (enabled) items.toList() else emptyList()

    fun update(enable: Boolean, subnets: Boolean = acceptRoutes, name: String = hostname, control: String = controlUrl): String {
        check(editable)
        require(validHostname(name) && validControlUrl(control))
        val result = root.toMutableMap()
        val next = endpoints.toMutableList()
        if (enabled) {
            val index = next.indexOf(owned.single())
            if (enable) next[index] = endpoint(subnets, name, control) else next.removeAt(index)
        } else if (enable) next.add(endpoint(subnets, name, control))
        if (next.isEmpty()) result.remove("endpoints") else result["endpoints"] = JsonArray(next)
        if (enable != enabled) {
            val route = root.getValue("route").jsonObject
            val rules = config.rules.toMutableList()
            if (enable) {
                // 保留前置 DNS 劫持和直连模式，避免已发布的私网路由被通用规则截走。
                val offset = rules.indexOfFirst { it.jsonObject["action"] == JsonPrimitive("hijack-dns") } + 1
                rules.add(offset, traffic)
                rules.add(0, incoming)
            } else {
                rules.remove(incoming)
                rules.remove(traffic)
            }
            result["route"] = JsonObject(route + ("rules" to JsonArray(rules)))
            result["dns"] = JsonObject(requireNotNull(dns) + mapOf(
                "servers" to JsonArray(if (enable) servers + resolver else servers - resolver),
                "rules" to JsonArray(if (enable) listOf(lookup) + queries else queries - lookup),
            ))
        }
        return NativeRules(JsonObject(result)).content()
    }

    fun acceptsLoginUrl(link: String): Boolean {
        val origin = normalizeControlUrl(controlUrl).ifEmpty { "https://login.tailscale.com" }
        val authority = link.removePrefix("https://").substringBefore('/')
        return link.startsWith("https://$authority/") && '\\' !in link &&
            authority.removeSuffix(":443").equals(origin.removePrefix("https://").removeSuffix(":443"), ignoreCase = true)
    }

    fun validKey(key: String) = key.length in 1..4096 && key.none { it.isWhitespace() || it.isISOControl() } &&
        (normalizeControlUrl(controlUrl).isNotEmpty() || (key.startsWith("tskey-auth-") && key != "tskey-auth-"))

    companion object {
        private val tag = JsonPrimitive("netproxy-tailscale")
        private val dnsTag = JsonPrimitive("netproxy-tailscale-dns")
        private fun JsonObject?.entriesOf(key: String) = this?.get(key)?.jsonArray.orEmpty()
        private val hostLabel = Regex("[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?")
        fun validHostname(value: String) = value.isEmpty() || hostLabel.matches(value)

        private val server = Regex("""https://([A-Za-z0-9.-]+|\[[a-fA-F0-9:.]+])(?::([0-9]{1,5}))?""")
        fun normalizeControlUrl(input: String): String {
            val value = input.trim()
            val url = value.lowercase().removeSuffix("/")
            if (url.isEmpty() || !validControlUrl(url)) return value
            return when (val origin = url.removeSuffix(":443")) {
                "https://controlplane.tailscale.com", "https://login.tailscale.com" -> ""
                else -> origin
            }
        }

        fun validControlUrl(value: String): Boolean {
            if (value.isEmpty()) return true
            val (host, port) = server.matchEntire(value)?.destructured ?: return false
            if (port.isNotEmpty() && (port.startsWith('0') || port.toInt() !in 1..65535)) return false
            if (!host.startsWith('[')) return host.length <= 253 && host.split('.').all(hostLabel::matches)
            val address = host.substring(1, host.lastIndex)
            val parts = address.split("::")
            val groups = parts.filter(String::isNotEmpty).flatMap { it.split(':') }
            return groups.all { it.length in 1..4 && '.' !in it } &&
                (parts.size == 1 && groups.size == 8 || parts.size == 2 && groups.size < 8)
        }

        private fun endpoint(subnets: Boolean, name: String, control: String) = buildJsonObject {
            put("type", "tailscale")
            put("tag", tag)
            if (control.isNotEmpty()) put("control_url", control)
            if (name.isNotEmpty()) put("hostname", name)
            put("state_directory", "../../data/singbox/tailscale")
            put("taildrop_directory", "../../data/singbox/tailscale/files")
            put("accept_routes", subnets)
        }
        private val resolver = buildJsonObject {
            put("type", "tailscale")
            put("tag", dnsTag)
            put("endpoint", tag)
            put("accept_search_domain", true)
        }
        private val lookup = buildJsonObject { put("preferred_by", dnsTag); put("server", dnsTag) }
        private val traffic = buildJsonObject { put("preferred_by", tag); put("outbound", tag) }
        private val incoming = buildJsonObject { put("inbound", tag); put("action", "reject") }

        fun isPriorityRule(rule: JsonObject) = rule == lookup || rule == traffic || rule == incoming
    }
}
