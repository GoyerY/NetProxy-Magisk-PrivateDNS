package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.ServiceStatusSnapshot

/** 将服务快照归并为仪表盘状态。 */
object DashboardSnapshotReducer {
    fun reduce(
        current: CatalogDashboardUiState,
        service: ServiceStatusSnapshot,
        nowMillis: Long,
    ): CatalogDashboardUiState {
        val nowSeconds = nowMillis / 1000
        val displayedReadyAt = service.readyAt
        val displayedUptime = if (displayedReadyAt > 0 && service.state == "ready") {
            (nowSeconds - displayedReadyAt).coerceAtLeast(0)
        } else {
            service.uptimeSeconds
        }
        val ready = service.state == "ready"

        return current.copy(
            loading = false,
            serviceStatusKnown = true,
            serviceState = service.state,
            serviceError = service.error,
            readyAt = displayedReadyAt,
            uptimeSeconds = displayedUptime,
            outboundMode = service.outboundMode,
            availableOutboundModes = service.availableOutboundModes.toList(),
            downloadTotal = service.downloadTotal,
            uploadTotal = service.uploadTotal,
            cpuUsage = service.cpuPercent.takeIf { ready },
            memoryUsage = service.memoryPercent.takeIf { ready },
        )
    }
}
