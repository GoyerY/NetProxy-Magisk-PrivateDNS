package com.fanjv.netproxy.feature.logs.presentation

import org.jetbrains.compose.resources.getString
import com.fanjv.netproxy.core.ui.component.notifyUser
import androidx.compose.animation.core.AnimationState
import androidx.compose.animation.core.animateTo
import androidx.compose.animation.core.snap
import androidx.compose.foundation.interaction.DragInteraction
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalDensity
import org.jetbrains.compose.resources.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fanjv.netproxy.shared.resources.*
import com.fanjv.netproxy.core.ui.component.AppDialog
import com.fanjv.netproxy.core.ui.component.AppDialogButton
import com.fanjv.netproxy.core.ui.component.AppSnackbarHost
import com.fanjv.netproxy.core.ui.component.BackIconButton
import com.fanjv.netproxy.core.ui.component.ContentStatus
import com.fanjv.netproxy.core.ui.component.BlurredBar
import com.fanjv.netproxy.core.ui.component.CardItem
import com.fanjv.netproxy.core.ui.component.DialogActionRole
import com.fanjv.netproxy.core.ui.component.ManagerMenu
import com.fanjv.netproxy.core.ui.component.appBarOverscroll
import com.fanjv.netproxy.core.ui.component.deferredTopPadding
import com.fanjv.netproxy.core.ui.component.groupedCardItems
import com.fanjv.netproxy.core.ui.component.rememberAppSnackbarHostState
import com.fanjv.netproxy.core.ui.component.pageListPadding
import com.fanjv.netproxy.core.ui.component.rememberBlurBackdrop
import com.fanjv.netproxy.feature.logs.data.LogItem
import com.fanjv.netproxy.feature.logs.data.LogLevel
import com.fanjv.netproxy.feature.logs.data.LogType
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import top.yukonga.miuix.kmp.basic.DropdownEntry
import top.yukonga.miuix.kmp.basic.DropdownItem
import top.yukonga.miuix.kmp.basic.MiuixScrollBehavior
import top.yukonga.miuix.kmp.basic.Scaffold
import top.yukonga.miuix.kmp.glass.GlassTabRow
import top.yukonga.miuix.kmp.glass.GlassTabRowDefaults
import top.yukonga.miuix.kmp.basic.Text
import com.fanjv.netproxy.core.ui.component.AppTopAppBar as TopAppBar
import top.yukonga.miuix.kmp.blur.layerBackdrop
import top.yukonga.miuix.kmp.theme.MiuixTheme
import top.yukonga.miuix.kmp.utils.scrollEndHaptic
import kotlin.math.abs

data class LogReportActions(val save: () -> Unit, val share: (() -> Unit)? = null)

/** 日志页：查看并导出服务与内核日志。 */
@Composable
fun LogsScreen(
    viewModel: LogsViewModel,
    reportActions: @Composable ((String, Boolean) -> Unit) -> LogReportActions,
    onBack: () -> Unit
) {
    val logsState by viewModel.state.collectAsStateWithLifecycle()
    val scope = rememberCoroutineScope()
    val snackbarHostState = rememberAppSnackbarHostState()
    val listState = rememberLazyListState()
    val clearSuccessMessage = stringResource(Res.string.clear_logs_success)
    val clearFailedMessage = stringResource(Res.string.clear_logs_failed)

    fun showMessage(message: String, isError: Boolean = false) {
        scope.launch { snackbarHostState.notifyUser(message, isError) }
    }

    var selectedTabIndex by remember { mutableIntStateOf(0) }
    var isCardView by remember { mutableStateOf(true) }
    var level by remember { mutableStateOf<LogLevel?>(null) }
    var clearTarget by remember { mutableStateOf<LogType?>(null) }

    val currentType = remember(selectedTabIndex) {
        when (selectedTabIndex) {
            0 -> LogType.SERVICE
            else -> LogType.KERNEL
        }
    }

    LaunchedEffect(currentType) {
        viewModel.refresh(currentType)
    }

    val content = logsState[currentType]
    val logs = remember(content.entries, level) { content.filtered(level) }
    LaunchedEffect(currentType, content.error) {
        if (content.error.isNotEmpty() && content.entries.isNotEmpty()) {
            snackbarHostState.notifyUser(getString(Res.string.logs_read_failed)) { viewModel.refresh(currentType) }
        }
    }

    val export = reportActions(::showMessage)

    val tabs = listOf(
        stringResource(Res.string.service_logs),
        stringResource(Res.string.kernel_logs)
    )

    val scrollBehavior = MiuixScrollBehavior()
    val dynamicTopPadding = remember(scrollBehavior) {
        { 12.dp * (1f - scrollBehavior.state.collapsedFraction) }
    }
    val backdrop = rememberBlurBackdrop()

    val canChangeView = !content.loading && (content.entries.isNotEmpty() || content.error.isEmpty())
    val canScroll = logs.isNotEmpty()
    val handoffDistance = with(LocalDensity.current) { 1.dp.toPx() }
    var jumpJob by remember { mutableStateOf<Job?>(null) }
    LaunchedEffect(currentType, isCardView) {
        jumpJob?.cancel()
        listState.interactionSource.interactions.collect {
            if (it is DragInteraction.Start) jumpJob?.cancel()
        }
    }

    fun jumpToLogEdge(bottom: Boolean) {
        if (!canScroll) return
        jumpJob?.cancel()
        jumpJob = scope.launch {
            val state = scrollBehavior.state
            suspend fun moveTitle(offset: Float) {
                if (state.heightOffset == offset) return
                AnimationState(state.heightOffset).animateTo(offset, scrollBehavior.snapAnimationSpec ?: snap()) {
                    // 到达可见终点即交接，不等待弹簧最后的微小位移。
                    if (abs(value - offset) <= handoffDistance) {
                        state.heightOffset = offset
                        cancelAnimation()
                    } else {
                        state.heightOffset = value
                    }
                }
            }

            // 与手势顺序一致：先收起标题再滚动；回到首条后才展开标题。
            if (bottom) {
                if (!listState.canScrollForward && !listState.canScrollBackward) return@launch
                moveTitle(state.heightOffsetLimit)
                // 跳到底部留白，完整显示最后一条长日志。
                listState.animateScrollToItem(logs.size)
            } else coroutineScope {
                launch(start = CoroutineStart.UNDISPATCHED) {
                    snapshotFlow {
                        listState.firstVisibleItemIndex == 0 && listState.firstVisibleItemScrollOffset <= handoffDistance
                    }.first { it }
                    moveTitle(0f)
                    state.contentOffset = 0f
                }
                listState.animateScrollToItem(0)
            }
        }
    }
    ManagerMenu(
        entries = listOf(
            DropdownEntry(
                items = listOf(
                    DropdownItem(
                        text = stringResource(if (isCardView) Res.string.raw_view else Res.string.card_view),
                        enabled = canChangeView,
                        onClick = { isCardView = !isCardView },
                    ),
                    DropdownItem(
                        text = stringResource(Res.string.log_level),
                        children = (listOf(null) + LogLevel.entries).map { option ->
                            DropdownItem(
                                text = option?.label() ?: stringResource(Res.string.activity_all),
                                selected = level == option,
                                onClick = {
                                    if (level != option) {
                                        jumpJob?.cancel()
                                        level = option
                                        listState.requestScrollToItem(0)
                                        scrollBehavior.state.heightOffset = 0f
                                        scrollBehavior.state.contentOffset = 0f
                                    }
                                },
                            )
                        },
                    ),
                    DropdownItem(
                        text = stringResource(Res.string.log_jump),
                        enabled = canScroll,
                        children = listOf(
                            DropdownItem(
                                text = stringResource(Res.string.scroll_to_top),
                                onClick = { jumpToLogEdge(bottom = false) },
                            ),
                            DropdownItem(
                                text = stringResource(Res.string.scroll_to_bottom),
                                onClick = { jumpToLogEdge(bottom = true) },
                            ),
                        ),
                    ),
                    DropdownItem(
                        text = stringResource(Res.string.log_export),
                        onClick = export.save.takeIf { export.share == null },
                        children = export.share?.let { share -> listOf(
                            DropdownItem(text = stringResource(Res.string.send_log), onClick = share),
                            DropdownItem(text = stringResource(Res.string.save_log), onClick = export.save),
                        ) }.orEmpty(),
                    ),
                ),
            ),
            DropdownEntry(
                items = listOf(
                    DropdownItem(
                        text = stringResource(Res.string.clear_logs_now),
                        enabled = canChangeView,
                        onClick = { clearTarget = currentType },
                    ),
                ),
            ),
        ),
        description = stringResource(Res.string.more_options),
    ) { moreButton ->
        Scaffold(
            snackbarHost = { AppSnackbarHost(snackbarHostState) },
            topBar = {
                BlurredBar(backdrop) {
                    TopAppBar(
                        title = stringResource(Res.string.logs) + (level?.let { " · ${it.label()}" } ?: ""),
                        navigationIcon = {
                            BackIconButton(onClick = onBack)
                        },
                        actions = { moreButton() },
                        scrollBehavior = scrollBehavior,
                        contentOffset = {
                            if (listState.canScrollBackward) -1f else scrollBehavior.state.heightOffset
                        },
                        bottomContent = {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 12.dp)
                                    .padding(bottom = 6.dp)
                                    .deferredTopPadding(dynamicTopPadding)
                            ) {
                                GlassTabRow(
                                    tabs = tabs,
                                    selectedIndex = selectedTabIndex,
                                    onSelect = { selectedTabIndex = it },
                                    backdrop = null,
                                    modifier = Modifier.fillMaxWidth(),
                                    colors = GlassTabRowDefaults.primaryColors().copy(
                                        selectedContentColor = MiuixTheme.colorScheme.onPrimary,
                                    ),
                                )
                            }
                        }
                    )
                }
            },
        ) { innerPadding ->
            LazyColumn(
                state = listState,
                modifier = Modifier
                    .fillMaxSize()
                    .then(if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier)
                    .scrollEndHaptic()
                    .appBarOverscroll(scrollBehavior)
                    .nestedScroll(scrollBehavior.nestedScrollConnection),
                contentPadding = innerPadding.pageListPadding(top = 6.dp, horizontal = 12.dp),
                overscrollEffect = null
            ) {
                if (logs.isEmpty()) {
                    item {
                        ContentStatus(
                            padding = PaddingValues(0.dp),
                            text = stringResource(when {
                                content.entries.isNotEmpty() -> Res.string.no_matching_logs
                                content.error.isNotEmpty() -> Res.string.logs_read_failed
                                else -> Res.string.no_logs
                            }),
                            loading = content.loading,
                                onRetry = if (content.error.isNotEmpty() && content.entries.isEmpty())
                                    ({ viewModel.refresh(currentType) }) else null,
                            modifier = Modifier.fillParentMaxSize(),
                        )
                    }
                } else {
                    if (isCardView) {
                        itemsIndexed(logs) { index, item ->
                            if (index > 0) Spacer(Modifier.height(12.dp))
                            LogItemCard(item = item, type = currentType)
                        }
                    } else {
                        rawLogItems(logs = logs)
                    }
                    // 保留跳转锚点，最后一条日志可能超过一屏。
                    item("end") {}
                }
            }
        }
    }

    AppDialog(
        show = clearTarget != null,
        title = stringResource(Res.string.clear_logs_now),
        onDismissRequest = { clearTarget = null },
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AppDialogButton(
                text = stringResource(Res.string.common_cancel),
                modifier = Modifier.weight(1f),
                onClick = { clearTarget = null },
            )
            AppDialogButton(
                text = stringResource(Res.string.common_confirm),
                modifier = Modifier.weight(1f),
                role = DialogActionRole.Destructive,
                onClick = {
                    val target = clearTarget
                    clearTarget = null
                    if (target != null) {
                        viewModel.clear(target) { success ->
                            showMessage(
                                if (success) clearSuccessMessage else clearFailedMessage,
                                isError = !success,
                            )
                        }
                    }
                },
            )
        }
    }
}

private fun LazyListScope.rawLogItems(logs: List<LogItem>) {
    groupedCardItems(
        keyPrefix = "raw-log",
        items = logs.mapIndexed { index, item ->
            CardItem(key = index.toString()) {
                Text(
                    text = item.rawLine,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp,
                    color = MiuixTheme.colorScheme.onSurface,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(
                            start = 12.dp,
                            end = 12.dp,
                            top = if (index == 0) 13.dp else 1.dp,
                            bottom = if (index == logs.lastIndex) 13.dp else 1.dp,
                        )
                )
            }
        }
    )
}
