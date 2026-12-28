package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components

import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.NodeEditFields
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Card
import top.yukonga.miuix.kmp.preference.SwitchPreference

private val protocols = listOf("vless", "vmess", "shadowsocks", "trojan", "hysteria2", "tuic", "anytls")
private val flows = listOf("none", "xtls-rprx-vision")
private val securities = listOf("auto", "none", "zero", "aes-128-gcm", "chacha20-poly1305")
private val methods = listOf(
    "aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305",
    "2022-blake3-aes-128-gcm", "2022-blake3-aes-256-gcm", "2022-blake3-chacha20-poly1305",
)
private val obfuscations = listOf("none", "salamander")
private val congestionControls = listOf("cubic", "bbr", "new_reno")
private val relayModes = listOf("quic", "native")

@Composable
internal fun ServerConfigSection(draft: NodeEditFields, update: UpdateNode, validate: Boolean) = with(draft) {
    Column {
        EditorTitle(stringResource(Res.string.basic_settings), first = true)
        EditorField(tag, Res.string.node_tag, error = if (validate && tag.isBlank()) Res.string.node_tag_empty else null) { update { copy(tag = it) } }
        ProtocolSelector(type, protocols, { update { copy(type = it) } })
        EditorField(server, Res.string.server_address_label, error = if (validate && server.isBlank()) Res.string.server_address_empty else null) { update { copy(server = it) } }
        EditorField(serverPort, Res.string.server_port_label, numeric = true, error = if (validate && !hasServerPort) Res.string.server_port_empty else null) { update { copy(serverPort = it) } }
        EditorTitle(stringResource(Res.string.protocol_specific_config, type.uppercase()))
        when (type) {
            "vless" -> {
                EditorField(uuid, Res.string.user_id) { update { copy(uuid = it) } }
                Card(modifier = editorItem) {
                    EditorDropdown(Res.string.flow_control, flow, flows) { update { copy(flow = it) } }
                }
            }
            "vmess" -> {
                EditorField(uuid, Res.string.user_id) { update { copy(uuid = it) } }
                Card(modifier = editorItem) {
                    EditorDropdown(Res.string.security_label, security, securities) { update { copy(security = it) } }
                }
                EditorField(alterId, Res.string.alterid_label, numeric = true) { update { copy(alterId = it) } }
            }
            "shadowsocks" -> {
                Card(modifier = editorItem) {
                    EditorDropdown(Res.string.method_label, method, methods) { update { copy(method = it) } }
                }
                EditorField(password, Res.string.password_key_label) { update { copy(password = it) } }
                EditorField(plugin, Res.string.plugin_label) { update { copy(plugin = it) } }
                EditorField(pluginOpts, Res.string.plugin_options) { update { copy(pluginOpts = it) } }
            }
            "trojan", "anytls" -> EditorField(password, Res.string.password_only) { update { copy(password = it) } }
            "hysteria2" -> {
                EditorField(password, Res.string.password_label) { update { copy(password = it) } }
                EditorField(upMbps, Res.string.up_mbps, numeric = true) { update { copy(upMbps = it) } }
                EditorField(downMbps, Res.string.down_mbps, numeric = true) { update { copy(downMbps = it) } }
                Card(modifier = editorItem) {
                    EditorDropdown(Res.string.obfs_type, obfsType, obfuscations) { update { copy(obfsType = it) } }
                }
                if (obfsType != "none") {
                    EditorField(obfsPassword, Res.string.obfs_password) { update { copy(obfsPassword = it) } }
                }
            }
            "tuic" -> {
                EditorField(uuid, Res.string.user_id_uuid) { update { copy(uuid = it) } }
                EditorField(password, Res.string.password_label) { update { copy(password = it) } }
                Card(modifier = editorItem) {
                    EditorDropdown(Res.string.congestion_control, congestionControl, congestionControls) {
                        update { copy(congestionControl = it) }
                    }
                    EditorDropdown(Res.string.udp_relay_mode, udpRelayMode, relayModes) { update { copy(udpRelayMode = it) } }
                    SwitchPreference(
                        title = stringResource(Res.string.udp_over_stream), checked = udpOverStream,
                        onCheckedChange = { update { copy(udpOverStream = it) } },
                    )
                    SwitchPreference(
                        title = stringResource(Res.string.zero_rtt_handshake), checked = zeroRttHandshake,
                        onCheckedChange = { update { copy(zeroRttHandshake = it) } },
                    )
                }
                EditorField(heartbeat, Res.string.heartbeat_interval_seconds) { update { copy(heartbeat = it) } }
            }
        }
        if (supportsPortHopping) {
            EditorField(serverPorts, Res.string.server_ports_hop) { update { copy(serverPorts = it) } }
            EditorField(hopInterval, Res.string.hop_interval_seconds) { update { copy(hopInterval = it) } }
        }
    }
}
