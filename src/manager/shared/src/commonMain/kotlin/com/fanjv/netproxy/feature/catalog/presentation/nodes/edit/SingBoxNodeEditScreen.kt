package com.fanjv.netproxy.feature.catalog.presentation.nodes.edit

import androidx.compose.foundation.lazy.rememberLazyListState
import com.fanjv.netproxy.core.ui.component.ContentStatus
import com.fanjv.netproxy.core.ui.component.SnackbarNoticeEffect
import com.fanjv.netproxy.core.ui.resolve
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
import com.fanjv.netproxy.core.ui.component.AppTopAppBar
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
    val state by viewModel.state.collectAsStateWithLifecycle()
    SnackbarNoticeEffect(state.noticeId, state.error.resolve(), true, snackbarHostState, viewModel::clearNotice)
    var failed by remember(nodeRef) { mutableStateOf(false) }
    var validate by remember(nodeRef) { mutableStateOf(false) }
    val list = rememberLazyListState()
    val editor = nodeEditViewModel(key = "node-edit/$nodeRef") { NodeEditViewModel() }
    val nodeDraft by editor.draft.collectAsStateWithLifecycle()
    val draft = nodeDraft?.fields ?: NodeEditFields()

    LaunchedEffect(nodeRef, failed) {
        if (failed || editor.draft.value != null) return@LaunchedEffect
        try {
            val content = viewModel.loadNodeConfigContent(nodeRef)
            currentCoroutineContext().ensureActive()
            editor.initialize(content)
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            failed = true
        }
    }

    Scaffold(
        snackbarHost = { AppSnackbarHost(snackbarHostState) },
        topBar = {
            BlurredBar(backdrop) {
                AppTopAppBar(
                    title = stringResource(Res.string.edit_node),
                    scrollBehavior = scrollBehavior,
                    isContentScrolled = { list.canScrollBackward },
                    navigationIcon = { BackIconButton(onClick = onBack) },
                    actions = {
                        ActionButtons(enabled = nodeDraft != null && state.operation.isEmpty(), onSave = {
                            if (draft.tag.isBlank() || draft.server.isBlank() || !draft.hasServerPort) {
                                validate = true
                                list.requestScrollToItem(0)
                                return@ActionButtons
                            }
                            val snapshot = editor.draft.value ?: return@ActionButtons
                            viewModel.saveNodeConfigContent(nodeRef, snapshot.toJson().toString()) { success ->
                                if (success && editor.draft.value == snapshot) onBack()
                            }
                        })
                    }
                )
            }
        }
    ) { innerPadding ->
        if (nodeDraft == null) {
            ContentStatus(innerPadding, stringResource(Res.string.nodes_edit_read_failed),
                loading = !failed, onRetry = { failed = false })
            return@Scaffold
        }
        Box(modifier = if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier) {
            LazyColumn(
                state = list,
                modifier = Modifier
                    .fillMaxSize()
                    .scrollEndHaptic()
                    .overScrollVertical()
                    .nestedScroll(scrollBehavior.nestedScrollConnection),
                contentPadding = innerPadding.pageListPadding(),
                overscrollEffect = null
            ) {
                item { ServerConfigSection(draft, editor::update, validate) }
                item { TransportSection(draft, editor::update) }
                item { TlsConfigSection(draft, editor::update) }
            }
        }
    }
}
