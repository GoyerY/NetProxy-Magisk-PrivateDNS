package com.fanjv.netproxy.core.ui.component

import android.os.Build
import androidx.compose.runtime.Composable
import androidx.compose.ui.res.stringResource

internal actual val systemConfirmsCopy: Boolean get() = Build.VERSION.SDK_INT >= 33

@Composable
internal actual fun platformSystemLabel(action: String): String = stringResource(when (action) {
    "copy" -> android.R.string.copy
    "ok" -> android.R.string.ok
    else -> android.R.string.cancel
})
