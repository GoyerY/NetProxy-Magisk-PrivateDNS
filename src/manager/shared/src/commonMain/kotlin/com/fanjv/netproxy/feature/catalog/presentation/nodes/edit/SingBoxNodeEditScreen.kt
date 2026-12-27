package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import org.jetbrains.compose.resources.stringResource
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.viewmodel.compose.viewModel as nodeEditViewModel
import com.fanjv.netproxy.shared.resources.*
import com.fanjv.netproxy.core.ui.component.AdaptiveTopAppBar
import com.fanjv.netproxy.core.ui.component.AppSnackbarHost
import com.fanjv.netproxy.core.ui.component.BackIconButton
import com.fanjv.netproxy.core.ui.component.BlurredBar
import com.fanjv.netproxy.core.ui.component.rememberAppSnackbarHostState
import com.fanjv.netproxy.core.ui.component.pageListPadding
import com.fanjv.netproxy.core.ui.component.rememberBlurBackdrop
import com.fanjv.netproxy.feature.catalog.presentation.nodes.CatalogNodesViewModel
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components.ActionButtons
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components.ServerConfigSection
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components.TlsConfigSection
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components.TransportSection
import com.fanjv.netproxy.feature.catalog.presentation.nodes.edit.components.ValidationPanel
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import top.yukonga.miuix.kmp.basic.MiuixScrollBehavior
import top.yukonga.miuix.kmp.basic.Scaffold
import top.yukonga.miuix.kmp.blur.layerBackdrop
import top.yukonga.miuix.kmp.utils.overScrollVertical
import top.yukonga.miuix.kmp.utils.scrollEndHaptic

/** sing-box 节点编辑页：按协议编辑出站配置。 */
@Composable
fun SingBoxNodeEditScreen(
    viewModel: CatalogNodesViewModel,
    nodeRef: String,
    onBack: () -> Unit
) {
    val backdrop = rememberBlurBackdrop()
    val scrollBehavior = MiuixScrollBehavior()
    val snackbarHostState = rememberAppSnackbarHostState()
    var notice by remember { mutableStateOf("") }
    var noticeId by remember { mutableStateOf(0L) }

    ValidationPanel(
        eventId = noticeId,
        message = notice,
        isError = true,
        hostState = snackbarHostState,
        onConsumed = { notice = "" }
    )

    // 在 composable 层取字符串资源以供回调使用
    val nodeTagEmpty = stringResource(Res.string.node_tag_empty)
    val serverAddressEmpty = stringResource(Res.string.server_address_empty)
    val serverPortEmpty = stringResource(Res.string.server_port_empty)
    val saveFailedCheckPermission = stringResource(Res.string.save_failed_check_permission)
    val editor = nodeEditViewModel(key = "node-edit/$nodeRef") { NodeEditViewModel() }
    val nodeDraft by editor.draft.collectAsStateWithLifecycle()
    val draft = nodeDraft?.fields ?: NodeEditFields()

    LaunchedEffect(nodeRef) {
        if (editor.draft.value != null) return@LaunchedEffect
        try {
            val content = viewModel.loadNodeConfigContent(nodeRef)
            currentCoroutineContext().ensureActive()
            editor.initialize(content)
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            notice = saveFailedCheckPermission
            noticeId++
        }
    }

    Scaffold(
        snackbarHost = { AppSnackbarHost(snackbarHostState) },
        topBar = {
            BlurredBar(backdrop) {
                AdaptiveTopAppBar(
                    title = stringResource(Res.string.edit_node),
                    scrollBehavior = scrollBehavior,
                    navigationIcon = { BackIconButton(onClick = onBack) },
                    actions = {
                        ActionButtons(onSave = {
                            if (draft.tag.isBlank()) {
                                notice = nodeTagEmpty
                                noticeId++
                                return@ActionButtons
                            }
                            if (draft.server.isBlank()) {
                                notice = serverAddressEmpty
                                noticeId++
                                return@ActionButtons
                            }
                            if (draft.serverPort.isBlank()) {
                                notice = serverPortEmpty
                                noticeId++
                                return@ActionButtons
                            }

                            val snapshot = editor.draft.value ?: return@ActionButtons
                            viewModel.saveNodeConfigContent(nodeRef, snapshot.toJson().toString()) { success ->
                                if (success && editor.draft.value == snapshot) {
                                    onBack()
                                } else if (!success) {
                                    notice = saveFailedCheckPermission
                                    noticeId++
                                }
                            }
                        })
                    }
                )
            }
        }
    ) { innerPadding ->
        Box(modifier = if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier) {
            LazyColumn(
                modifier = Modifier
                    .fillMaxSize()
                    .scrollEndHaptic()
                    .overScrollVertical()
                    .nestedScroll(scrollBehavior.nestedScrollConnection),
                contentPadding = innerPadding.pageListPadding(),
                overscrollEffect = null
            ) {
                item { ServerConfigSection(draft, editor::update) }
                item { TransportSection(draft, editor::update) }
                item { TlsConfigSection(draft, editor::update) }
            }
        }
    }
}
