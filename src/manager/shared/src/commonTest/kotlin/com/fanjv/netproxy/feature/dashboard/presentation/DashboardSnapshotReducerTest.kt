package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.HostAvailability
import com.fanjv.netproxy.core.module.ApiConnectionState
import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import kotlin.test.assertEquals
import kotlin.test.Test

class DashboardSnapshotReducerTest {
    @Test
    fun `uses resource percentages from the first snapshot`() {
        val reducer = DashboardSnapshotReducer
        val initial = CatalogDashboardUiState(connection = HostAvailability(ApiConnectionState.READY, "10.0.0.2"))

        val state = reducer.reduce(
            initial,
            service(
                download = 3_000,
                upload = 1_500,
                cpuPercent = 40f,
                memoryPercent = 25f
            ),
        )

        assertEquals(3_000, state.downloadTotal)
        assertEquals(1_500, state.uploadTotal)
        assertEquals(40f, state.cpuUsage)
        assertEquals(25f, state.memoryUsage)
        assertEquals("10.0.0.2", state.internalIp)
    }

    @Test
    fun `uses server uptime including after a restart`() {
        val reducer = DashboardSnapshotReducer

        val first = reducer.reduce(
            CatalogDashboardUiState(),
            service(pid = 10, uptimeSeconds = 6),
        )
        val restarted = reducer.reduce(
            first,
            service(pid = 11, uptimeSeconds = 1),
        )

        assertEquals(6, first.uptimeSeconds)
        assertEquals(1, restarted.uptimeSeconds)
    }

    @Test
    fun `shows the effective runtime outbound mode`() {
        val reducer = DashboardSnapshotReducer

        val state = reducer.reduce(
            CatalogDashboardUiState(),
            service(outboundMode = "Direct", configuredOutboundMode = "Rule"),
        )

        assertEquals("Direct", state.outboundMode)
    }

    @Test
    fun `preserves custom modes from native status`() {
        val snapshot = service(outboundMode = "Office").copy(
            availableOutboundModes = listOf("Office", "Direct")
        )
        val state = DashboardSnapshotReducer.reduce(
            CatalogDashboardUiState(), snapshot
        )
        assertEquals("Office", state.outboundMode)
        assertEquals(listOf("Office", "Direct"), state.availableOutboundModes)
    }

    private fun service(
        pid: Int = 10,
        uptimeSeconds: Long = 0,
        download: Long = 0,
        upload: Long = 0,
        cpuPercent: Float? = null,
        memoryPercent: Float? = null,
        outboundMode: String = "Rule",
        configuredOutboundMode: String = outboundMode
    ) = ServiceStatusSnapshot(
        state = "ready",
        pid = pid,
        uptimeSeconds = uptimeSeconds,
        downloadTotal = download,
        uploadTotal = upload,
        cpuPercent = cpuPercent,
        memoryPercent = memoryPercent,
        outboundMode = outboundMode,
        configuredOutboundMode = configuredOutboundMode
    )
}
