package com.fanjv.netproxy.core.ui

import com.fanjv.netproxy.core.api.ModuleApiException
import com.fanjv.netproxy.shared.resources.*
import kotlinx.coroutines.CancellationException
import org.jetbrains.compose.resources.getString
import androidx.compose.runtime.Composable
import org.jetbrains.compose.resources.stringResource
import org.jetbrains.compose.resources.StringResource

/** 延迟到界面层解析的用户可见文案，避免 ViewModel 固定写入本地化文本。 */
sealed interface UiText {
    data object Empty : UiText

    data class Plain(val value: String) : UiText

    data class SharedResource(val id: StringResource, val args: List<Any> = emptyList()) : UiText
}

class UiTextException(val text: UiText) : IllegalArgumentException()

fun String.toUiText(): UiText = UiText.Plain(this)

internal fun String.errorResource(): StringResource? = when (this) {
    "api.connection_failed", "api.disconnected" -> Res.string.no_module_title
    "api.unauthorized" -> Res.string.module_key_rejected
    "api.secret_invalid" -> Res.string.module_secret_invalid
    "api.timeout" -> Res.string.error_timeout
    "api.invalid_response" -> Res.string.error_invalid_response
    "api.unsupported_schema" -> Res.string.error_api_version
    "api.forbidden" -> Res.string.error_access_denied
    "config.conflict" -> Res.string.inbound_conflict
    "inbound.not_confirmed" -> Res.string.inbound_apply_unconfirmed
    "inbound.restart_required" -> Res.string.inbound_restart_required
    else -> null
}

fun Throwable.toUiText(): UiText = when (this) {
    is UiTextException -> text
    is CancellationException -> throw this
    else -> (this as? ModuleApiException)?.resultCode?.errorResource()?.let { UiText.SharedResource(it) }
        ?: message?.takeIf(String::isNotBlank)?.toUiText()
        ?: UiText.SharedResource(Res.string.error_generic)
}

// 协程内直接反馈的操作与页面状态共用同一份错误码映射。
internal suspend fun Throwable.noticeMessage(): String = when (val text = toUiText()) {
    UiText.Empty -> ""
    is UiText.Plain -> text.value
    is UiText.SharedResource -> getString(text.id, *text.args.toTypedArray())
}

@Composable
fun UiText.resolve(): String = when (this) {
    UiText.Empty -> ""
    is UiText.Plain -> value
    is UiText.SharedResource -> stringResource(id, *args.toTypedArray())
}
