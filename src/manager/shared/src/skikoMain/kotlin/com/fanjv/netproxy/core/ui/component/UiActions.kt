package com.fanjv.netproxy.core.ui.component

import androidx.compose.runtime.Composable
import androidx.compose.ui.text.PlatformTextStyle
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.stringResource

internal actual fun platformNoFontPadding(): PlatformTextStyle? = null

internal actual val systemConfirmsCopy: Boolean = false

@Composable
internal actual fun platformSystemLabel(action: String): String = stringResource(when (action) {
    "copy" -> Res.string.web_editor_copy
    "ok" -> Res.string.common_confirm
    else -> Res.string.common_cancel
})
