package com.fanjv.netproxy.core.ui.component

import com.fanjv.netproxy.shared.resources.*
import com.fanjv.netproxy.core.module.ApiConnectionState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import org.jetbrains.compose.resources.StringResource
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Scaffold
import top.yukonga.miuix.kmp.blur.layerBackdrop

@Composable
fun HostPage(
    title: StringResource,
    onReconnect: () -> Unit,
    onBack: () -> Unit,
    maxWidth: Dp = 760.dp,
    content: @Composable () -> Unit,
) = ManagerPageFrame {
    val availability = LocalHostAvailability.current
    // 暂时失去访问权限时仍保留编辑器的文本、revision 和导航条目的 ViewModel。
    val holder = rememberSaveableStateHolder()
    if (availability?.available == true) {
        holder.SaveableStateProvider("content") {
            ManagerReadablePane(maxWidth, content)
        }
    } else {
        val backdrop = rememberBlurBackdrop()
        Scaffold(topBar = {
            BlurredBar(backdrop) {
                AdaptiveTopAppBar(title = stringResource(title),
                    navigationIcon = { BackIconButton(onClick = onBack) })
            }
        }) { padding ->
            ContentStatus(padding, stringResource(if (availability?.state == ApiConnectionState.UNAUTHORIZED)
                    Res.string.module_key_rejected else Res.string.no_module_title),
                loading = availability == null, retryLabel = stringResource(Res.string.no_module_summary),
                onRetry = onReconnect,
                modifier = if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier)
        }
    }
}
