package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.ServiceStatusSnapshot

/** 将服务快照归并为仪表盘状态。 */
class DashboardSnapshotReducer {
    private var lastCpuSample: ServiceStatusSnapshot? = null

    private fun baseline(service: ServiceStatusSnapshot) = lastCpuSample?.takeIf {
        service.state == "ready" && it.coreStartedAtMillis == service.coreStartedAtMillis && it.pid == service.pid
    }

    // 补采只读取基线，不缩短下一帧的正常采样窗口。
    internal fun cpuUsage(service: ServiceStatusSnapshot): Float? {
        val previous = baseline(service) ?: return null
        val system = service.systemCpuTicks - previous.systemCpuTicks
        val process = service.processCpuTicks - previous.processCpuTicks
        if (system <= 0 || process < 0) return null
        return (process.toDouble() / system * service.cpuCount.coerceAtLeast(1) * 100).toFloat()
    }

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
        val previous = baseline(service)
        val unchanged = previous != null && service.systemCpuTicks <= previous.systemCpuTicks
        val cpuUsage = if (unchanged) current.cpuUsage else cpuUsage(service)
        if (!unchanged) lastCpuSample = service.takeIf { ready && it.systemCpuTicks > 0 }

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
            cpuUsage = cpuUsage,
            memoryUsage = service.memoryPercent.takeIf { ready },
        )
    }
}
