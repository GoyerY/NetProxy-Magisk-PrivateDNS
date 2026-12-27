package com.fanjv.netproxy.core.ui.component

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.PlatformTextStyle

internal expect fun platformNoFontPadding(): PlatformTextStyle?

internal expect fun Modifier.onSecondaryClick(action: (() -> Unit)?): Modifier

@Composable
internal expect fun PlatformBackHandler(enabled: Boolean = true, onBack: () -> Unit)
