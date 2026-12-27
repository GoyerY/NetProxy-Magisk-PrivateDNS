package com.fanjv.netproxy.core.ui.component

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.PointerMatcher
import androidx.compose.foundation.onClick
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.pointer.PointerButton

@OptIn(ExperimentalFoundationApi::class)
internal actual fun Modifier.onSecondaryClick(action: (() -> Unit)?): Modifier =
    if (action == null) this else onClick(matcher = PointerMatcher.mouse(PointerButton.Secondary), onClick = action)
