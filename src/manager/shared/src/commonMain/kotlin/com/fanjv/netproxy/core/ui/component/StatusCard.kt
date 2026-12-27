package com.fanjv.netproxy.core.ui.component

import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import top.yukonga.miuix.kmp.basic.BasicComponent
import top.yukonga.miuix.kmp.basic.Icon
import top.yukonga.miuix.kmp.icon.MiuixIcons
import top.yukonga.miuix.kmp.icon.symbol.Error1
import top.yukonga.miuix.kmp.icon.symbol.Info
import top.yukonga.miuix.kmp.preference.ArrowPreference
import top.yukonga.miuix.kmp.symbol.toImageVector
import top.yukonga.miuix.kmp.theme.MiuixTheme

@Composable
internal fun StatusCard(
    title: String,
    modifier: Modifier = Modifier,
    summary: String? = null,
    informational: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val icon = @Composable {
        val symbol = if (informational) MiuixIcons.Symbol.Info else MiuixIcons.Symbol.Error1
        Icon(symbol.toImageVector(), null, Modifier.padding(end = 12.dp),
            tint = if (informational) MiuixTheme.colorScheme.primary else MiuixTheme.colorScheme.error)
    }
    AppContentCard(modifier.fillMaxWidth()) {
        if (onClick == null) BasicComponent(title = title, summary = summary, startAction = icon)
        else ArrowPreference(title = title, summary = summary, startAction = icon, onClick = onClick)
    }
}
