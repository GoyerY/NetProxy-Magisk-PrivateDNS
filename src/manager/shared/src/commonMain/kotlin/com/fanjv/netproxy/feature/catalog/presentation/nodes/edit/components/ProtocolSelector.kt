package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components

import androidx.compose.runtime.Composable
import com.fanjv.netproxy.shared.resources.*
import top.yukonga.miuix.kmp.basic.Card
import com.fanjv.netproxy.core.ui.component.AppDropdown as OverlayDropdownPreference

/** 节点协议选择器。 */
@Composable
internal fun ProtocolSelector(
    selectedProtocol: String,
    availableProtocols: List<String>,
    onProtocolSelected: (String) -> Unit,
) {
    val protocols = if (selectedProtocol in availableProtocols) availableProtocols else availableProtocols + selectedProtocol
    Card(modifier = editorItem) {
        OverlayDropdownPreference(
            title = org.jetbrains.compose.resources.stringResource(Res.string.protocol_type),
            items = protocols.map(String::uppercase),
            selectedIndex = protocols.indexOf(selectedProtocol),
            onSelectedIndexChange = { index ->
                protocols.getOrNull(index)?.let(onProtocolSelected)
            }
        )
    }
}
