package com.fanjv.netproxy.feature.routing.model

import kotlinx.serialization.json.*
import kotlin.test.*

class TailnetTest {
    private val original = NativeRules.parse("""
        {
          "dns": {"servers":[{"tag":"dns-proxy","type":"local"}],"rules":[{"rule_set":"cn","server":"dns-proxy"}]},
          "route": {"rules":[{"clash_mode":"Direct","outbound":"direct"},{"action":"sniff"},
            {"action":"hijack-dns"},{"clash_mode":"Proxy","outbound":"Proxy"},{"rule_set":"cn","outbound":"direct"}]},
          "outbounds": [{"type":"direct","tag":"direct"}],
          "unknown": {"preserve":true}
        }
    """.trimIndent())

    @Test
    fun nativeRoutingAndDnsRoundTrip() {
        val base = Tailnet(original)
        assertTrue(base.editable)
        assertFalse(base.enabled)
        val enabled = NativeRules.parse(base.update(true))
        val tailnet = Tailnet(enabled)
        assertTrue(tailnet.enabled)
        assertFalse(tailnet.acceptRoutes)
        val tag = enabled.root.getValue("endpoints").jsonArray.single().jsonObject.getValue("tag")
        assertEquals(JsonPrimitive("netproxy-tailscale"), tag)
        assertEquals(tag, enabled.rules.first().jsonObject["inbound"])
        val hijack = enabled.rules.indexOfFirst { it.jsonObject["action"] == JsonPrimitive("hijack-dns") }
        assertTrue(hijack > 0)
        assertEquals(tag, enabled.rules[hijack + 1].jsonObject["preferred_by"])
        assertEquals(JsonPrimitive("Proxy"), enabled.rules[hijack + 2].jsonObject["clash_mode"])
        val dns = enabled.root.getValue("dns").jsonObject
        val server = dns.getValue("servers").jsonArray.last().jsonObject
        assertEquals(tag, server["endpoint"])
        assertEquals(server["tag"], dns.getValue("rules").jsonArray.first().jsonObject["preferred_by"])
        assertEquals(6, enabled.automaticInsertion)
        assertTrue(enabled.canSetDns(null, RuleField.Domain.policyRule("example.org", "Proxy"), RuleDns.Follow))
        val subnets = Tailnet(NativeRules.parse(tailnet.update(true, true)))
        assertTrue(subnets.acceptRoutes)
        assertEquals(enabled.root, NativeRules.parse(subnets.update(true, false)).root)
        assertEquals(original.root, NativeRules.parse(subnets.update(false)).root)
    }

    @Test
    fun nameSurvivesSubnetChangesAndCanBeReset() {
        val enabled = Tailnet(original).update(true)
        val named = Tailnet(NativeRules.parse(enabled)).update(true, name = "home-PC")
        val current = Tailnet(NativeRules.parse(named))
        assertTrue(current.editable)
        assertEquals("home-PC", current.hostname)
        val routes = Tailnet(NativeRules.parse(current.update(true, true)))
        assertEquals(current.hostname, routes.hostname)
        assertEquals(enabled, routes.update(true, false, ""))
        assertTrue(Tailnet.validHostname("a"))
        assertTrue(Tailnet.validHostname("a".repeat(63)))
        for (name in listOf("-a", "a-", "a.b", "a b", "a".repeat(64))) {
            assertFailsWith<IllegalArgumentException> { current.update(true, name = name) }
        }
        assertFalse(Tailnet(NativeRules.parse(named.replace("home-PC", "other.device"))).editable)
        assertFalse(Tailnet(NativeRules.parse(named.replace("\"hostname\"", "\"auth_key\""))).editable)
    }

    @Test
    fun controlServerRoundTripAndLogin() {
        val official = Tailnet(original).update(true)
        val base = Tailnet(NativeRules.parse(official))
        assertTrue(base.acceptsLoginUrl("https://login.tailscale.com/a/example"))
        assertFalse(base.acceptsLoginUrl("https://hs.example.org/register/example"))
        assertFalse(base.validKey("preauth-example"))
        assertTrue(base.validKey("tskey-auth-example"))
        val control = Tailnet.normalizeControlUrl(" HTTPS://HS.Example.org:8443/ ")
        assertEquals("https://hs.example.org:8443", control)
        val custom = Tailnet(NativeRules.parse(base.update(true, control = control)))
        assertTrue(custom.editable)
        assertTrue(custom.validKey("preauth-example"))
        assertFalse(custom.validKey("bad key"))
        assertTrue(custom.acceptsLoginUrl("$control/register/example"))
        for (url in listOf("https://hs.example.org/a", "https://login.tailscale.com/a", "$control@other.example.org/a", "javascript:example")) {
            assertFalse(custom.acceptsLoginUrl(url))
        }
        val renamed = Tailnet(NativeRules.parse(custom.update(true, true, "desk")))
        assertEquals(control, renamed.controlUrl)
        assertEquals(official, custom.update(true, control = ""))
        assertEquals(original.root, NativeRules.parse(custom.update(false)).root)
    }

    @Test
    fun controlServerValidation() {
        assertEquals("", Tailnet.normalizeControlUrl("https://controlplane.tailscale.com:443/"))
        assertTrue(Tailnet.validControlUrl("https://[2001:db8::1]:8443"))
        for (input in listOf("/", "http://hs.example.org", "https://host:65536", "https://user@host", "https://host/?token=1",
            "https://host/#part", "https://host/admin", "https://host:0", "https://.invalid", "https://a..b", "https://[::::]")) {
            assertFalse(Tailnet.validControlUrl(Tailnet.normalizeControlUrl(input)), input)
        }
    }

    @Test
    fun customEntriesAreNotOverwritten() {
        val managed = Tailnet(original).update(true)
        for (content in listOf(
            managed.replace("netproxy-tailscale", "custom"),
            managed.replace("\"accept_routes\"", "\"ephemeral\":true,\"accept_routes\""),
            managed.replace("netproxy-tailscale-dns", "other-resolver"),
            original.content().replace("\"direct\"", "\"netproxy-tailscale\""),
        )) {
            val custom = Tailnet(NativeRules.parse(content))
            assertFalse(custom.editable)
            assertFailsWith<IllegalStateException> { custom.update(!custom.enabled) }
        }
    }
}
