package com.fanjv.netproxy.core.ui.component

import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.Clipboard
import androidx.compose.ui.platform.LocalClipboard
import com.fanjv.netproxy.core.editor.input.plainText
import com.fanjv.netproxy.core.editor.input.plainTextClipEntry
import com.fanjv.netproxy.shared.resources.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.icon.MiuixIcons
import top.yukonga.miuix.kmp.icon.symbol.AppSettings
import top.yukonga.miuix.kmp.symbol.toImageVector

internal expect val systemConfirmsCopy: Boolean

internal suspend fun Clipboard.copyText(text: String): Boolean = try {
    setClipEntry(plainTextClipEntry(text))
    true
} catch (error: CancellationException) {
    throw error
} catch (_: Exception) {
    false
}

internal suspend fun Clipboard.pasteText(): String? = try {
    getClipEntry()?.plainText()
} catch (error: CancellationException) {
    throw error
} catch (_: Exception) {
    null
}

@Composable
internal fun CopyTextButton(text: String, modifier: Modifier = Modifier, role: DialogActionRole = DialogActionRole.Normal) {
    val clipboard = LocalClipboard.current
    val scope = rememberCoroutineScope()
    var copied by remember(text) { mutableStateOf<Boolean?>(null) }
    if (copied == false) FieldError(stringResource(Res.string.error_copy_failed))
    AppDialogButton(
        text = if (copied == true) stringResource(Res.string.apps_copied) else platformSystemLabel("copy"),
        onClick = { scope.launch { copied = clipboard.copyText(text) } },
        modifier = modifier, role = role,
    )
}

@Composable internal expect fun platformSystemLabel(action: String): String
internal fun platformAppIcon() = MiuixIcons.Symbol.AppSettings.toImageVector()
