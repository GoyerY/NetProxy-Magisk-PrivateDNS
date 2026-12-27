package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components

import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.NodeEditFields
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Card
import top.yukonga.miuix.kmp.basic.TextField
import top.yukonga.miuix.kmp.preference.SwitchPreference

private val fingerprints = listOf("chrome", "firefox", "safari", "randomised", "none")

@Composable
internal fun TlsConfigSection(draft: NodeEditFields, update: UpdateNode) = with(draft) {
    Column {
        EditorTitle(stringResource(Res.string.security_tls_config_security))
        Card(modifier = editorItem) {
            SwitchPreference(
                title = stringResource(Res.string.enable_tls), checked = tlsEnabled,
                onCheckedChange = { update { copy(tlsEnabled = it) } },
            )
        }
        if (tlsEnabled) {
            EditorField(serverName, Res.string.server_name) { update { copy(serverName = it) } }
            Card(modifier = editorItem) {
                SwitchPreference(
                    title = stringResource(Res.string.allow_insecure), checked = insecure,
                    onCheckedChange = { update { copy(insecure = it) } },
                )
                SwitchPreference(
                    title = stringResource(Res.string.disable_sni), checked = disableSni,
                    onCheckedChange = { update { copy(disableSni = it) } },
                )
            }
            EditorField(alpn, Res.string.alpn_label) { update { copy(alpn = it) } }
            Card(modifier = editorItem) {
                EditorDropdown(Res.string.utls_fingerprint, fingerprint, fingerprints) { update { copy(fingerprint = it) } }
                SwitchPreference(
                    title = stringResource(Res.string.enable_reality), checked = realityEnabled,
                    onCheckedChange = { update { copy(realityEnabled = it) } },
                )
            }
            if (realityEnabled) {
                EditorField(realityPublicKey, Res.string.reality_public_key) { update { copy(realityPublicKey = it) } }
                EditorField(realityShortId, Res.string.reality_short_id) { update { copy(realityShortId = it) } }
            }
            Card(modifier = editorItem) {
                SwitchPreference(
                    title = stringResource(Res.string.enable_ech), checked = echEnabled,
                    onCheckedChange = { update { copy(echEnabled = it) } },
                )
            }
            if (echEnabled) {
                TextField(
                    value = echConfig, onValueChange = { update { copy(echConfig = it) } },
                    label = stringResource(Res.string.ech_config_list),
                    minLines = 2, maxLines = 4, modifier = editorItem,
                )
                EditorField(echQueryServerName, Res.string.ech_dns_server_name) { update { copy(echQueryServerName = it) } }
            }
        }
    }
}
