package com.fanjv.netproxy.feature.dashboard.presentation

import androidx.compose.ui.geometry.Offset
import com.fanjv.netproxy.core.module.ServiceStatusSnapshot
import com.fanjv.netproxy.core.module.TrafficSample
import kotlin.test.assertEquals
import kotlin.test.Test

class TrafficTimelineReducerTest {
    private val service = ServiceStatusSnapshot("ready", coreStartedAtMillis = 1000)
    private val reducer = DashboardSnapshotReducer

    @Test
    fun `status alone does not sample and the first rate needs no local baseline`() {
        val initial = reducer.reduce(CatalogDashboardUiState(), service)
        assertEquals(0, initial.trafficSamples.size)
        val state = reducer.reduce(initial, service.copy(trafficSample = TrafficSample(2000, 200, 70)))
        assertEquals(200, state.downloadBytesPerSecond)
        assertEquals(70, state.uploadBytesPerSecond)
    }

    @Test
    fun `mode changes and replay do not add points but idle seconds do`() {
        val frame = service.copy(trafficSample = TrafficSample(2000, 200, 70))
        val first = reducer.reduce(CatalogDashboardUiState(), frame)
        val mode = reducer.reduce(first, service.copy(outboundMode = "Direct"))
        val replay = reducer.reduce(mode, frame.copy(outboundMode = "Direct"))
        assertEquals(first.trafficSamples, replay.trafficSamples)
        val idle = reducer.reduce(replay, service.copy(trafficSample = TrafficSample(3000, 0, 0)))
        assertEquals(2, idle.trafficSamples.size)
        assertEquals(0, idle.downloadBytesPerSecond)
    }

    @Test
    fun `stop restart and long gaps discard the previous timeline`() {
        val first = reducer.reduce(CatalogDashboardUiState(), service.copy(trafficSample = TrafficSample(2000, 200, 70)))
        for (next in listOf(service.copy(state = "stopped"), service.copy(coreStartedAtMillis = 3000))) {
            assertEquals(emptyList(), reducer.reduce(first, next).trafficSamples)
        }
        val later = TrafficSample(42_000, 50, 10)
        assertEquals(listOf(later), reducer.reduce(first, service.copy(trafficSample = later)).trafficSamples)
    }

    @Test
    fun `timeline is bounded`() {
        var state = CatalogDashboardUiState()
        repeat(65) { index ->
            state = reducer.reduce(state, service.copy(trafficSample = TrafficSample((index + 1) * 1000L, 0, 0)))
        }
        assertEquals(60, state.trafficSamples.size)
        assertEquals(6000, state.trafficSamples.first().timestampMillis)
    }

    @Test
    fun `empty and single samples always span the chart`() {
        val baseline = listOf(Offset(0f, 0f), Offset(1f, 0f))
        assertEquals(TrafficChartGeometry(baseline, baseline), trafficChartGeometry(emptyList()))
        val single = trafficChartGeometry(listOf(TrafficSample(1, 100, 0)))
        assertEquals(baseline, single.upload)
        val y = 100f / (100f * 1.15f)
        assertEquals(listOf(Offset(0f, y), Offset(1f, y)), single.download)
    }

    @Test
    fun `geometry stretches a short history across the chart`() {
        val geometry = trafficChartGeometry(
            listOf(TrafficSample(1, 0, 0), TrafficSample(2, 100, 50))
        )

        assertEquals(0f, geometry.download.first().x)
        assertEquals(1f, geometry.download.last().x)
    }

    @Test
    fun `geometry interpolation follows the target frame`() {
        val from = TrafficChartGeometry(
            download = listOf(Offset(0f, 0f), Offset(1f, 0.2f)),
            upload = listOf(Offset(0f, 0.4f), Offset(1f, 0.6f))
        )
        val to = TrafficChartGeometry(
            download = listOf(Offset(0f, 0.4f), Offset(0.5f, 0.8f), Offset(1f, 1f)),
            upload = listOf(Offset(0f, 0.2f), Offset(1f, 0.1f))
        )

        val halfway = to.download.indices.map { to.download.chartPoint(from.download, it, 0.5f) }

        assertEquals(3, halfway.size)
        assertEquals(0.2f, halfway[0].y)
        assertEquals(to.download[2], halfway[2])
        assertEquals(from.download[0], to.download.chartPoint(from.download, 0, 0f))
        assertEquals(to.download, to.download.indices.map { to.download.chartPoint(from.download, it, 1f) })
        assertEquals(to.upload, to.upload.indices.map { to.upload.chartPoint(from.upload, it, 1f) })
    }

}
