package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull

class DashboardCpuSampleTest {
    @Test
    fun onlyUsesPercentagesFromTheRunningService() {
        val running = ServiceStatusSnapshot("ready", cpuPercent = 0f, memoryPercent = 5.5f)
        val measured = DashboardSnapshotReducer.reduce(CatalogDashboardUiState(), running, 0)
        assertEquals(0f, measured.cpuUsage)
        assertEquals(5.5f, measured.memoryUsage)
        for (snapshot in listOf(running.copy(cpuPercent = null, memoryPercent = null), running.copy(state = "stopped"))) {
            val state = DashboardSnapshotReducer.reduce(measured, snapshot, 0)
            assertNull(state.cpuUsage)
            assertNull(state.memoryUsage)
        }
    }
}
