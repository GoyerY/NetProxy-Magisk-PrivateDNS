package com.fanjv.netproxy.core.ui.component

import com.fanjv.netproxy.core.ui.toUiText
import com.fanjv.netproxy.core.ui.UiText
import com.fanjv.netproxy.core.ui.resolve
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import com.fanjv.netproxy.core.api.ModuleApiException
import com.fanjv.netproxy.core.api.ApiConnection
import com.fanjv.netproxy.shared.resources.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.glass.GlassTextField as TextField
import top.yukonga.miuix.kmp.basic.Text

@Composable
fun ApiConnectionDialog(
    show: Boolean,
    readConnection: suspend () -> ApiConnection,
    connect: suspend (ApiConnection) -> Unit,
    remote: Boolean = false,
    notice: String? = null,
    onDismiss: () -> Unit,
) {
    var address by remember { mutableStateOf("") }
    var secret by remember { mutableStateOf("") }
    var loaded by remember { mutableStateOf(false) }
    var connecting by remember { mutableStateOf(false) }
    var request by remember { mutableStateOf<Job?>(null) }
    var error by remember { mutableStateOf<UiText>(UiText.Empty) }
    val invalidAddress = if (remote) Res.string.web_connection_invalid else Res.string.module_address_invalid
    val field = (error as? UiText.SharedResource)?.id
    val secretError = field == Res.string.module_secret_invalid || field == Res.string.module_key_rejected
    val scope = rememberCoroutineScope()
    val title = stringResource(Res.string.module_api_connection)
    val dismiss = { request?.cancel(); onDismiss() }
    LaunchedEffect(show) {
        loaded = false
        error = UiText.Empty
        if (show) {
            val saved = readConnection()
            address = saved.address
            secret = saved.secret
            loaded = true
        } else {
            secret = ""
        }
    }
    AppBottomSheet(show, title, dismiss) {
        Column(Modifier.padding(bottom = 12.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            if (notice != null) Text(notice)
            Column {
                TextField(colors = dialogTextFieldColors(field == invalidAddress), value = address, onValueChange = { address = it; error = UiText.Empty },
                    label = stringResource(if (remote) Res.string.web_api_address else Res.string.module_address),
                    singleLine = true, enabled = loaded && !connecting,
                    modifier = Modifier.fillMaxWidth())
                if (field == invalidAddress) FieldError(error.resolve())
            }
            Column {
                TextField(colors = dialogTextFieldColors(secretError), value = secret, onValueChange = { secret = it; error = UiText.Empty },
                    label = stringResource(Res.string.module_secret), singleLine = true, enabled = loaded && !connecting,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                    visualTransformation = PasswordVisualTransformation(),
                    modifier = Modifier.fillMaxWidth())
                if (secretError) FieldError(error.resolve())
            }
            if (error != UiText.Empty && field != invalidAddress && !secretError) FieldError(error.resolve())
            Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                AppDialogButton(platformSystemLabel("cancel"), modifier = Modifier.weight(1f), onClick = dismiss)
                AppDialogButton(stringResource(if (connecting) Res.string.module_connecting else Res.string.api_connect),
                    modifier = Modifier.weight(1f), enabled = loaded && !connecting && address.isNotBlank(),
                    role = DialogActionRole.Primary, onClick = {
                        if (!ApiConnection.isValidSecret(secret)) {
                            error = UiText.SharedResource(Res.string.module_secret_invalid)
                            return@AppDialogButton
                        }
                        connecting = true
                        error = UiText.Empty
                        request = scope.launch {
                            try { connect(ApiConnection(address.trim(), secret)); onDismiss() }
                            catch (cancelled: CancellationException) { throw cancelled }
                            catch (failure: Exception) {
                                error = when {
                                    failure is IllegalArgumentException -> UiText.SharedResource(invalidAddress)
                                    remote && failure is ModuleApiException && failure.resultCode == "api.connection_failed" ->
                                        UiText.SharedResource(Res.string.web_connection_failed)
                                    else -> failure.toUiText()
                                }
                            }
                            finally { connecting = false; request = null }
                        }
                    })
            }
        }
    }
}
