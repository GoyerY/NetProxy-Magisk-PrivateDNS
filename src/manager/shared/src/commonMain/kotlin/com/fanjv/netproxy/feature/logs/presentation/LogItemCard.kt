package com.fanjv.netproxy.feature.logs.presentation

import top.yukonga.miuix.kmp.icon.MiuixIcons
import top.yukonga.miuix.kmp.icon.symbol.ChevronForward
import top.yukonga.miuix.kmp.symbol.toImageVector
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import org.jetbrains.compose.resources.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.fanjv.netproxy.shared.resources.*
import com.fanjv.netproxy.core.ui.component.AppBadge
import com.fanjv.netproxy.core.ui.component.AppContentCard
import com.fanjv.netproxy.core.ui.component.BadgeTone
import com.fanjv.netproxy.feature.logs.data.LogItem
import com.fanjv.netproxy.feature.logs.data.LogLevel
import com.fanjv.netproxy.feature.logs.data.LogType
import com.fanjv.netproxy.feature.logs.data.OutboundFlow
import top.yukonga.miuix.kmp.basic.Icon
import top.yukonga.miuix.kmp.basic.Text
import top.yukonga.miuix.kmp.theme.MiuixTheme

@Composable
fun LogItemCard(item: LogItem, type: LogType) {
    val service = type == LogType.SERVICE
    AppContentCard(
        modifier = Modifier.fillMaxWidth(),
        insideMargin = PaddingValues(12.dp)
    ) {
        Column {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Row(
                    modifier = Modifier.weight(1f),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    if (service && item.result.isNotEmpty()) {
                        NativeResultBadge(item.result)
                    } else {
                        LogLevelBadge(level = item.level)
                    }
                    if (service) {
                        val component = nativeComponentLabel(item.tag)
                        val event = nativeEventLabel(item.event)
                        if (component.isNotEmpty()) {
                            AppBadge(component, BadgeTone.NEUTRAL, Modifier.weight(1f, fill = false))
                        }
                        if (event.isNotEmpty() && event != component) {
                            AppBadge(event, BadgeTone.NEUTRAL, Modifier.weight(2f, fill = false))
                        }
                    } else if (item.tag.isNotEmpty()) {
                        Text(
                            text = item.tag,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Bold,
                            color = MiuixTheme.colorScheme.onSurfaceVariantSummary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false)
                        )
                    }
                }
                if (item.timestamp.isNotEmpty()) {
                    Spacer(modifier = Modifier.width(8.dp))
                    Text(
                        text = item.timestamp,
                        fontSize = 11.sp,
                        color = MiuixTheme.colorScheme.onSurfaceVariantSummary,
                        maxLines = 1
                    )
                }
            }

            if (item.connectionId != null) {
                Spacer(modifier = Modifier.height(6.dp))
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    AppBadge(text = "#${item.connectionId}", tone = BadgeTone.CONNECTION)
                    if (item.latency != null) {
                        LatencyBadge(latency = item.latency, latencyMs = item.latencyMs)
                    }
                }
            }

            Spacer(modifier = Modifier.height(8.dp))
            if (!service && item.outboundFlow != null) {
                OutboundFlowView(flow = item.outboundFlow)
            } else {
                Text(
                    text = item.message,
                    fontSize = 13.sp,
                    color = MiuixTheme.colorScheme.onSurface,
                    lineHeight = 18.sp
                )
            }
            if (service && item.errorCode.isNotEmpty()) {
                Spacer(modifier = Modifier.height(4.dp))
                Text(
                    text = item.errorCode,
                    style = MiuixTheme.textStyles.footnote2,
                    color = MiuixTheme.colorScheme.onSurfaceVariantSummary,
                )
            }
        }
    }
}

@Composable
private fun nativeComponentLabel(component: String): String =
    when (component) {
        "service" -> stringResource(Res.string.log_component_service)
        "worker" -> stringResource(Res.string.log_component_worker)
        "subscription" -> stringResource(Res.string.subscriptions)
        "node" -> stringResource(Res.string.nodes)
        "mode" -> stringResource(Res.string.log_component_mode)
        "app" -> stringResource(Res.string.apps)
        "config" -> stringResource(Res.string.log_component_config)
        "network" -> stringResource(Res.string.log_component_network)
        "module" -> stringResource(Res.string.log_component_module)
        else -> component
    }

@Composable
private fun nativeEventLabel(event: String): String =
    when (event) {
        "service.start" -> stringResource(Res.string.log_event_start)
        "service.stop" -> stringResource(Res.string.log_event_stop)
        "service.reload" -> stringResource(Res.string.log_event_reload)
        "worker.start", "worker.run" -> "Worker"
        "network.watch" -> stringResource(Res.string.log_event_network_watch)
        "network.read" -> stringResource(Res.string.log_event_network_read)
        "network.policy" -> stringResource(Res.string.log_event_network_policy)
        "subscription.add" -> stringResource(Res.string.log_event_subscription_add)
        "subscription.edit" -> stringResource(Res.string.subscription_editor_edit_title)
        "subscription.update" -> stringResource(Res.string.log_event_subscription_update)
        "subscription.update-all" -> stringResource(Res.string.log_event_subscription_update_all)
        "subscription.remove" -> stringResource(Res.string.log_event_subscription_remove)
        "subscription.runtime-sync" -> stringResource(Res.string.log_event_runtime_sync)
        "subscription.effect" -> stringResource(Res.string.log_event_effect)
        "subscription.schedule" -> stringResource(Res.string.log_event_schedule)
        "node.append" -> stringResource(Res.string.node_add)
        "node.import" -> stringResource(Res.string.log_event_node_import)
        "node.edit" -> stringResource(Res.string.node_edit)
        "node.remove" -> stringResource(Res.string.node_delete)
        "node.select", "node.selection" -> stringResource(Res.string.log_event_node_select)
        "mode.apply" -> stringResource(Res.string.log_event_mode_apply)
        "app-policy.update" -> stringResource(Res.string.log_event_app_policy)
        "config.apply" -> stringResource(Res.string.log_event_config_apply)
        "config.rollback" -> stringResource(Res.string.log_event_config_rollback)
        "config.validate" -> stringResource(Res.string.log_event_config_validate)
        "module.boot" -> stringResource(Res.string.log_event_boot)
        "module.update" -> stringResource(Res.string.log_event_module_update)
        else -> event
    }

@Composable
private fun NativeResultBadge(result: String) {
    val (label, tone) = when (result) {
        "success", "recovered" -> stringResource(Res.string.log_result_success) to BadgeTone.SUCCESS
        "failed", "forced" -> stringResource(Res.string.log_result_failed) to BadgeTone.ERROR
        "persisted" -> stringResource(Res.string.log_result_persisted) to BadgeTone.WARNING
        "fallback" -> stringResource(Res.string.log_result_fallback) to BadgeTone.WARNING
        "partial" -> stringResource(Res.string.log_result_partial) to BadgeTone.WARNING
        "started" -> stringResource(Res.string.log_result_started) to BadgeTone.NEUTRAL
        "already-running" -> stringResource(Res.string.log_result_running) to BadgeTone.INFO
        "stopped" -> stringResource(Res.string.log_result_stopped) to BadgeTone.NEUTRAL
        "skipped" -> stringResource(Res.string.log_result_skipped) to BadgeTone.NEUTRAL
        else -> result to BadgeTone.NEUTRAL
    }
    AppBadge(text = label, tone = tone)
}

@Composable
private fun LatencyBadge(latency: String, latencyMs: Int?) {
    val tone = when {
        latencyMs == null -> BadgeTone.NEUTRAL
        latencyMs < 800 -> BadgeTone.SUCCESS
        latencyMs < 1500 -> BadgeTone.WARNING
        else -> BadgeTone.ERROR
    }
    AppBadge(text = latency, tone = tone)
}

@Composable
internal fun LogLevel.label() = if (this == LogLevel.UNKNOWN) stringResource(Res.string.log_unclassified) else name

@Composable
fun LogLevelBadge(level: LogLevel) {
    val tone = when (level) {
        LogLevel.INFO -> BadgeTone.INFO
        LogLevel.WARN -> BadgeTone.WARNING
        LogLevel.ERROR -> BadgeTone.ERROR
        LogLevel.DEBUG, LogLevel.TRACE -> BadgeTone.SUCCESS
        LogLevel.UNKNOWN -> BadgeTone.NEUTRAL
    }
    AppBadge(text = level.label(), tone = tone)
}

@Composable
fun OutboundFlowView(flow: OutboundFlow) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(
                MiuixTheme.colorScheme.surfaceContainer,
                RoundedCornerShape(8.dp)
            )
            .padding(10.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = stringResource(Res.string.source_label),
                    fontSize = 10.sp,
                    color = MiuixTheme.colorScheme.onSurfaceVariantSummary
                )
                Text(
                    text = flow.source,
                    fontSize = 13.sp,
                    fontWeight = FontWeight.Medium,
                    color = MiuixTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }

            Icon(
                imageVector = MiuixIcons.Symbol.ChevronForward.toImageVector(),
                contentDescription = null,
                tint = MiuixTheme.colorScheme.onSurfaceVariantSummary,
                modifier = Modifier
                    .size(16.dp)
                    .padding(horizontal = 2.dp)
            )

            Column(
                modifier = Modifier.weight(1f),
                horizontalAlignment = Alignment.End
            ) {
                Text(
                    text = stringResource(Res.string.destination_label),
                    fontSize = 10.sp,
                    color = MiuixTheme.colorScheme.onSurfaceVariantSummary
                )
                Text(
                    text = flow.target,
                    fontSize = 13.sp,
                    fontWeight = FontWeight.Medium,
                    color = MiuixTheme.colorScheme.onSurface,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
        }

        Spacer(modifier = Modifier.height(6.dp))
        val outboundTone = when (flow.outbound.lowercase()) {
            "direct" -> BadgeTone.SUCCESS
            "block", "reject" -> BadgeTone.ERROR
            else -> BadgeTone.PRIMARY
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.End
        ) {
            AppBadge(text = flow.outbound.uppercase(), tone = outboundTone)
        }
    }
}
