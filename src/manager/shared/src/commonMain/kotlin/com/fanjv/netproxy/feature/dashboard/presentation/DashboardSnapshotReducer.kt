package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import com.fanjv.netproxy.core.module.TrafficSample

/** 将服务快照归并为仪表盘状态。 */
object DashboardSnapshotReducer {
    private const val HISTORY_SIZE = 60

    fun reduce(
        current: CatalogDashboardUiState,
        service: ServiceStatusSnapshot,
    ): CatalogDashboardUiState {
        val ready = service.state == "ready"

        return current.copy(
            loading = false,
            serviceStatusKnown = true,
            serviceState = service.state,
            serviceError = service.error,
            coreStartedAtMillis = service.coreStartedAtMillis,
            uptimeSeconds = service.uptimeSeconds,
            trafficSamples = if (ready) timeline(current, service) else emptyList(),
            outboundMode = service.outboundMode,
            availableOutboundModes = service.availableOutboundModes.toList(),
            downloadTotal = service.downloadTotal,
            uploadTotal = service.uploadTotal,
            cpuUsage = service.cpuPercent.takeIf { ready },
            memoryUsage = service.memoryPercent.takeIf { ready },
        )
    }

    private fun timeline(current: CatalogDashboardUiState, service: ServiceStatusSnapshot): List<TrafficSample> {
        val samples = if (current.coreStartedAtMillis == service.coreStartedAtMillis) current.trafficSamples else emptyList()
        // REST 回读、模式变更和 SSE 重放都不是新采样。
        val sample = service.trafficSample ?: return samples
        val last = samples.lastOrNull() ?: return listOf(sample)
        if (sample.timestampMillis == last.timestampMillis) return samples
        if (sample.timestampMillis - last.timestampMillis !in 1..30_000L) return listOf(sample)
        val start = (samples.size + 1 - HISTORY_SIZE).coerceAtLeast(0)
        return samples.subList(start, samples.size) + sample
    }
}
