package com.fanjv.netproxy.core.ui.component

import top.yukonga.miuix.kmp.basic.SnackbarResult
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.getString
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import top.yukonga.miuix.kmp.basic.SnackbarDuration
import top.yukonga.miuix.kmp.basic.SnackbarHost
import top.yukonga.miuix.kmp.basic.SnackbarHostState

@Composable
fun rememberAppSnackbarHostState(): SnackbarHostState =
    remember { SnackbarHostState() }

@Composable
fun AppSnackbarHost(
    state: SnackbarHostState,
    modifier: Modifier = Modifier
) {
    SnackbarHost(
        state = state,
        modifier = modifier.padding(horizontal = 12.dp)
    )
}

internal suspend fun SnackbarHostState.notifyUser(
    message: String,
    isError: Boolean = false,
    retry: (() -> Unit)? = null,
) {
    if (message.isBlank() || newestSnackbarData()?.visuals?.message == message) return
    val result = showSnackbar(
        message = message,
        actionLabel = if (retry != null) getString(Res.string.common_retry) else null,
        withDismissAction = isError && retry == null,
        duration = if (isError || retry != null) SnackbarDuration.Long else SnackbarDuration.Short,
    )
    if (result == SnackbarResult.ActionPerformed) retry?.invoke()
}

@Composable
fun SnackbarNoticeEffect(
    eventId: Long,
    message: String,
    isError: Boolean,
    hostState: SnackbarHostState,
    onConsumed: () -> Unit
) {
    LaunchedEffect(eventId) {
        if (message.isBlank()) return@LaunchedEffect
        onConsumed()
        hostState.notifyUser(message, isError)
    }
}
