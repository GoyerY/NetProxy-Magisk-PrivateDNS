package com.fanjv.netproxy.core.ui.component

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import com.fanjv.netproxy.core.module.HostAvailability
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.ButtonDefaults
import top.yukonga.miuix.kmp.basic.InfiniteProgressIndicator
import top.yukonga.miuix.kmp.basic.Text
import top.yukonga.miuix.kmp.basic.TextButton
import top.yukonga.miuix.kmp.theme.MiuixTheme

val LocalHostAvailability = staticCompositionLocalOf<HostAvailability?> { null }

// 列表不足一屏时只将末尾提示居中，前面的内容保持原位。
internal object CenterListNotice : Arrangement.Vertical {
    override fun Density.arrange(totalSize: Int, sizes: IntArray, outPositions: IntArray) {
        var top = 0
        for (index in sizes.indices) {
            if (index == sizes.lastIndex) top += (totalSize - top - sizes[index]).coerceAtLeast(0) / 2
            outPositions[index] = top
            top += sizes[index]
        }
    }
}

@Composable
fun ContentStatus(
    padding: PaddingValues,
    text: String,
    loading: Boolean = false,
    modifier: Modifier = Modifier,
    hint: String? = null,
    retryLabel: String? = null,
    onRetry: (() -> Unit)? = null,
) {
    Box(modifier.fillMaxSize().padding(padding), contentAlignment = Alignment.Center) {
        StatusMessage(if (loading) null else text, hint = hint, retryLabel = retryLabel, onRetry = onRetry)
    }
}

@Composable
internal fun StatusMessage(
    text: String?,
    modifier: Modifier = Modifier,
    hint: String? = null,
    retryLabel: String? = null,
    onRetry: (() -> Unit)? = null,
) {
    Column(
        modifier.fillMaxWidth().padding(horizontal = 24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (text == null) {
            InfiniteProgressIndicator()
            return@Column
        }
        val color = MiuixTheme.colorScheme.onSurfaceVariantSummary
        Text(text, style = MiuixTheme.textStyles.body2, color = color, textAlign = TextAlign.Center)
        if (hint != null) Text(hint, style = MiuixTheme.textStyles.footnote1, color = color, textAlign = TextAlign.Center)
        if (onRetry != null) TextButton(
            text = retryLabel ?: stringResource(Res.string.common_retry),
            colors = ButtonDefaults.textButtonColors(color = Color.Transparent, textColor = MiuixTheme.colorScheme.primary),
            textStyle = MiuixTheme.textStyles.body2,
            insideMargin = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
            onClick = onRetry,
        )
    }
}

@Composable
internal fun PickerStatus(message: String?, onCancel: () -> Unit, onRetry: () -> Unit) {
    if (message == null) {
        StatusMessage(null, Modifier.padding(vertical = 16.dp))
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Text(message, Modifier.fillMaxWidth(), style = MiuixTheme.textStyles.body1,
            color = MiuixTheme.colorScheme.onSurfaceSecondary, textAlign = TextAlign.Center)
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            AppDialogButton(stringResource(Res.string.common_cancel), onCancel, Modifier.weight(1f))
            AppDialogButton(stringResource(Res.string.common_retry), onRetry, Modifier.weight(1f),
                role = DialogActionRole.Primary)
        }
    }
}
