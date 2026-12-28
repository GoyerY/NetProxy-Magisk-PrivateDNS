package com.fanjv.netproxy.core.ui.component

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LifecycleEventEffect
import com.fanjv.netproxy.shared.resources.Res
import com.fanjv.netproxy.shared.resources.back
import kotlinx.coroutines.launch
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Icon
import top.yukonga.miuix.kmp.basic.Text
import top.yukonga.miuix.kmp.blur.LayerBackdrop
import top.yukonga.miuix.kmp.blur.rememberLayerBackdrop
import top.yukonga.miuix.kmp.icon.MiuixIcons
import top.yukonga.miuix.kmp.icon.symbol.Back
import top.yukonga.miuix.kmp.symbol.toImageVector
import top.yukonga.miuix.kmp.theme.MiuixTheme
import top.yukonga.miuix.kmp.theme.MiuixTheme.colorScheme

/**
 * 跨屏幕复用的通用小组件：返回按钮、模糊栏容器、状态标签。
 */

/**
 * 详情页通用的顶栏返回按钮；在 RTL 布局下水平镜像图标。
 */
@Composable
fun BackIconButton(onClick: () -> Unit) {
    AppBarButton(onClick = onClick) {
        val layoutDirection = LocalLayoutDirection.current
        val icon = MiuixIcons.Symbol.Back.toImageVector()
        Icon(
            modifier = Modifier.graphicsLayer {
                if (!icon.autoMirror && layoutDirection == LayoutDirection.Rtl) scaleX = -1f
            },
            imageVector = icon,
            contentDescription = stringResource(Res.string.back),
            tint = colorScheme.onSurface,
        )
    }
}

@Composable
fun rememberCommitAction(
    commit: suspend () -> Boolean,
): (() -> Unit) -> Unit {
    val scope = rememberCoroutineScope()
    var committing by remember { mutableStateOf(false) }
    return { action ->
        if (!committing) {
            committing = true
            scope.launch {
                try { if (commit()) action() } finally { committing = false }
            }
        }
    }
}

@Composable
fun rememberCommitOnLeave(requestCommit: () -> Unit): (() -> Unit) -> Unit {
    LifecycleEventEffect(Lifecycle.Event.ON_STOP) { requestCommit() }
    var leaving by remember { mutableStateOf(false) }
    return { action ->
        if (!leaving) {
            leaving = true
            requestCommit()
            action()
        }
    }
}

/** 当模糊可用时创建模糊背景层（[LayerBackdrop]），否则返回 null。 */
@Composable
fun rememberBlurBackdrop(): LayerBackdrop? {
    if (!platformSupportsBackdrop()) return null
    return rememberLayerBackdrop(backgroundColor = colorScheme.surface)
}

internal expect fun platformSupportsBackdrop(): Boolean

/** 顶/底栏的模糊容器：有背景层时做纹理模糊，否则原样透传。 */
@Composable
fun BlurredBar(
    backdrop: LayerBackdrop?,
    content: @Composable () -> Unit,
) {
    CompositionLocalProvider(LocalBarBackdrop provides backdrop) {
        content()
    }
}

/** 小号状态标签（带背景色的圆角文字）。 */
@Composable
fun StatusTag(
    label: String,
    modifier: Modifier = Modifier,
    backgroundColor: Color,
    contentColor: Color
) {
    Box(
        modifier = modifier
            .background(
                color = backgroundColor,
                shape = RoundedCornerShape(6.dp)
            )
    ) {
        Text(
            modifier = Modifier.padding(horizontal = 5.dp, vertical = 2.dp),
            text = label,
            color = contentColor,
            style = MiuixTheme.textStyles.footnote2.copy(
                fontSize = 9.sp,
                fontWeight = FontWeight(750)
            ),
            maxLines = 1,
            softWrap = false
        )
    }
}
