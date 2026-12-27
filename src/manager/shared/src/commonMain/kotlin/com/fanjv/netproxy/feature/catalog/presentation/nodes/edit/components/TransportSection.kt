package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components

import androidx.compose.foundation.layout.Column
import androidx.compose.runtime.Composable
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.NodeEditFields
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Card
import com.fanjv.netproxy.core.ui.component.AppDropdown

private val types = listOf("none", "ws", "grpc", "http", "httpupgrade")
private val labels = types.map { if (it == "none") "DIRECT (TCP)" else it.uppercase() }

@Composable
internal fun TransportSection(draft: NodeEditFields, update: UpdateNode) = with(draft) {
    Column {
        EditorTitle(stringResource(Res.string.transport_settings))
        Card(modifier = editorItem) {
            AppDropdown(
                title = stringResource(Res.string.transport_protocol),
                items = labels,
                selectedIndex = types.indexOf(transportType).coerceAtLeast(0),
                onSelectedIndexChange = { update { copy(transportType = types[it]) } },
            )
        }
        when (transportType) {
            "ws", "httpupgrade", "http", "h2" -> {
                EditorField(path, Res.string.path_default) { update { copy(path = it) } }
                EditorField(host, Res.string.domain_name_host) { update { copy(host = it) } }
            }
            "grpc" -> EditorField(serviceName, Res.string.service_name) { update { copy(serviceName = it) } }
        }
    }
}
