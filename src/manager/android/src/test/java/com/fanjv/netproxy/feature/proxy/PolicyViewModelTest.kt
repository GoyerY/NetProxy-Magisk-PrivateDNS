package com.fanjv.netproxy.feature.proxy

import com.fanjv.netproxy.core.api.ApiTestRequest
import com.fanjv.netproxy.core.api.NetProxyApiClient
import com.fanjv.netproxy.core.api.ModuleEvent
import com.fanjv.netproxy.core.api.ModuleHttpResponse
import com.fanjv.netproxy.core.api.TestApiTransport
import com.fanjv.netproxy.core.api.apiSuccess
import com.fanjv.netproxy.core.ui.UiText
import com.fanjv.netproxy.feature.proxy.data.PolicyGroup
import com.fanjv.netproxy.feature.proxy.data.PolicyMember
import com.fanjv.netproxy.feature.proxy.data.PolicyRepository
import com.fanjv.netproxy.feature.proxy.data.PolicySnapshot
import com.fanjv.netproxy.feature.proxy.data.withRuntime
import com.fanjv.netproxy.feature.proxy.presentation.PolicyData
import com.fanjv.netproxy.feature.proxy.presentation.PolicyState
import com.fanjv.netproxy.feature.proxy.presentation.PolicyViewModel
import com.fanjv.netproxy.feature.proxy.presentation.displayMembers
import com.fanjv.netproxy.feature.proxy.presentation.displayName
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicReference
import kotlin.time.Duration.Companion.seconds
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.job
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.Assert.assertSame

class PolicyViewModelTest {
    @Test fun feedbackReusesMembersButNewCoreDropsOldSelectionAndLatency() {
        val member = PolicyMember("node", "socks")
        val group = PolicyGroup("Proxy", "selector", false, listOf(member))
        val config = PolicySnapshot(listOf(group), false, 0)
        val running = PolicySnapshot(
            listOf(group.copy(items = listOf(member.copy(delay = 42)), selectable = true, selected = "node")), true, 1,
        )
        val state = PolicyState(PolicyData(config, running))
        val initial = state.snapshot!!
        assertEquals(42, initial.groups.single().items.single().delay)
        assertEquals("node", initial.groups.single().selected)
        val busy = state.copy(noticeId = 1, operating = true)
        assertTrue(initial === busy.snapshot)
        assertFalse(busy.canSelect(initial.groups.single(), initial.groups.single().items.single()))

        val restarted = running.copy(groups = listOf(group), coreIdentity = 2)
        val updated = busy.copy(data = busy.data.copy(runtime = restarted)).snapshot!!.groups.single()
        assertEquals("", updated.selected)
        assertEquals(0, updated.items.single().delay)
    }

    @Test fun changingOnlySelectionReusesMemberListsWithoutLeakingOldConfig() {
        val member = PolicyMember("node", "socks")
        val group = PolicyGroup("Proxy", "selector", false, listOf(member))
        val config = PolicySnapshot(listOf(group), false, 0)
        val live = group.copy(selectable = true, selected = "node")
        val initial = PolicyData(config, PolicySnapshot(listOf(live), true, 1))
        val next = initial.copy(runtime = PolicySnapshot(listOf(live.copy(selected = "")), true, 1))
        assertSame(initial.snapshot!!.groups.single().items, next.snapshot!!.groups.single().items)
        assertEquals("", next.snapshot!!.groups.single().selected)
        val renamed = group.copy(items = listOf(member.copy(name = "new")))
        assertEquals("new", next.copy(configured = config.copy(groups = listOf(renamed)))
            .snapshot!!.groups.single().items.single().name)
    }

    @Test fun stoppedEventsReusePersistedMembersWithoutAnotherConfigRead() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val events = Channel<ModuleEvent>(Channel.UNLIMITED)
        val requests = CopyOnWriteArrayList<ApiTestRequest>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                requests += request
                return apiSuccess(snapshot(live = false))
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in events) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        try {
            vm.setVisible(true)
            withTimeout(5_000) { vm.state.first { it.stopped && !it.loading } }
            for (revision in listOf("a", "b")) {
                val selected = "Example/$revision"
                val payload = snapshot(live = false, selected = "Example/日本")
                    .replace("Example/日本", selected)
                    .replaceFirst("{", "{\"config_revision\":\"$revision\",")
                events.send(ModuleEvent("groups", apiSuccess(payload).content))
                val state = withTimeout(5_000) { vm.state.first { it.data.runtime?.configRevision == revision } }
                val group = state.snapshot!!.groups.first()
                assertEquals(selected, group.items.last().tag)
                assertEquals(selected, state.selectedMember(group))
            }
            assertEquals(1, requests.count { it.query["source"] == "config" })
            assertEquals(1, requests.count { it.query.isEmpty() })
        } finally {
            scope.cancel()
        }
    }

    @Test fun runtimeChangesOnlyReadConfigurationWhenRevisionChanges() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val updates = Channel<ModuleEvent>(Channel.UNLIMITED)
        val reads = Channel<Unit>(Channel.UNLIMITED)
        val currentConfig = AtomicReference(snapshot(live = false))
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                if (request.query["source"] != "config") return apiSuccess(snapshot())
                val config = currentConfig.get()
                reads.send(Unit)
                return apiSuccess(config)
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in updates) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        suspend fun publish(revision: String, selected: String) {
            val payload = snapshot(selected = selected).replaceFirst("{", "{\"config_revision\":\"$revision\",")
            updates.send(ModuleEvent("groups", apiSuccess(payload).content))
        }
        try {
            vm.setVisible(true)
            withTimeout(5_000) { reads.receive() }
            publish("config-a", "direct")
            withTimeout(5_000) { reads.receive() }
            publish("config-a", "Example/日本")
            withTimeout(5_000) { vm.state.first { it.snapshot?.groups?.first()?.selected == "Example/日本" } }
            assertTrue(reads.tryReceive().isFailure)

            currentConfig.set(snapshot(live = false, selected = "Example/日本"))
            publish("config-b", "Example/日本")
            withTimeout(5_000) {
                reads.receive()
                val updated = vm.state.first { it.data.configured?.groups?.first()?.configuredDefault == "Example/日本" }
                assertEquals("Example/日本", updated.data.configured?.groups?.first()?.configuredDefault)
            }
            for (selected in listOf("direct", "Example/日本")) {
                currentConfig.set(snapshot(live = false, selected = selected))
                updates.send(ModuleEvent("groups", """{"schema":1,"ok":false,"code":"api.event_too_large","message":"","data":null}"""))
                withTimeout(5_000) {
                    reads.receive()
                    vm.state.first { it.data.configured?.groups?.first()?.configuredDefault == selected }
                }
            }
        } finally {
            scope.cancel()
        }
    }

    @Test fun mainSessionKeepsSelectionCurrentWithoutProxyScreenCollector() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val updates = Channel<ModuleEvent>(Channel.UNLIMITED)
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) = apiSuccess(snapshot(live = false))

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in updates) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        fun PolicyState.selected() = snapshot?.groups?.first()?.selected.orEmpty()
        try {
            vm.setVisible(true)
            updates.send(groupsEvent())
            withTimeout(5_000) { vm.state.first { it.selected() == "direct" } }

            // With no screen collecting, the main session must still accept a core update.
            updates.send(ModuleEvent("groups", apiSuccess(snapshot(selected = "Example/日本")).content))
            withTimeout(5_000) { vm.state.first { it.selected() == "Example/日本" } }
            assertEquals("Example/日本", vm.state.first().selected())

            updates.send(ModuleEvent("groups", apiSuccess(snapshot(live = false)).content))
            val stopped = withTimeout(5_000) { vm.state.first { it.data.runtimeConfirmed && it.data.runtime?.live == false } }
            assertEquals("", stopped.selected())
            assertEquals(2, stopped.snapshot?.groups?.size)
        } finally {
            scope.cancel()
        }
    }

    @Test fun replayDoesNotCancelForegroundConfirmation() = runTest {
        val pending = CompletableDeferred<ModuleHttpResponse>()
        val reading = CompletableDeferred<Unit>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) =
                if (request.query["source"] == "config") apiSuccess(snapshot(live = false)) else {
                    reading.complete(Unit)
                    pending.await()
                }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                consume(groupsEvent())
                awaitCancellation()
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        vm.setVisible(false)
        vm.setVisible(true)
        reading.await()
        testScheduler.runCurrent()
        assertFalse(vm.state.value.live)
        pending.complete(apiSuccess(snapshot(selected = "Example/日本")))
        vm.state.first { it.live }
        assertEquals("Example/日本", vm.state.value.snapshot?.groups?.first()?.selected)
        assertTrue(vm.state.value.live)
    }

    @Test fun resumeConfirmsSelectionWithoutEventsAndKeepsCardsUntilReadback() = runBlocking {
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val reads = Channel<CompletableDeferred<ModuleHttpResponse>>(Channel.UNLIMITED)
        val calls = CopyOnWriteArrayList<ApiTestRequest>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                calls += request
                if (request.query["source"] == "config") return apiSuccess(snapshot(live = false))
                val result = CompletableDeferred<ModuleHttpResponse>()
                reads.send(result)
                return result.await()
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) = awaitCancellation()
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        fun PolicyState.selected() = snapshot?.groups?.first()?.selected.orEmpty()
        try {
            vm.setVisible(true)
            withTimeout(5_000) { reads.receive() }.complete(apiSuccess(snapshot()))
            withTimeout(5_000) { vm.state.first { it.live && it.selected() == "direct" } }
            vm.setVisible(false)
            vm.setVisible(true)
            val resume = withTimeout(5_000) { reads.receive() }
            assertEquals("direct", vm.state.value.selected())
            assertFalse(vm.state.value.live)
            vm.select("Work / 组", "Example/日本")
            assertTrue(calls.none { it.mutation })
            resume.complete(apiSuccess(snapshot(selected = "Example/日本")))
            withTimeout(5_000) { vm.state.first { it.live && it.selected() == "Example/日本" } }

            vm.setVisible(false)
            vm.setVisible(true)
            withTimeout(5_000) { reads.receive() }.complete(apiSuccess(snapshot(live = false)))
            val stopped = withTimeout(5_000) { vm.state.first { it.data.runtimeConfirmed && it.data.runtime?.live == false } }
            assertEquals("", stopped.selected())
            assertFalse(stopped.live)
        } finally {
            scope.cancel()
        }
    }

    @Test fun nestedTestUsesGroupsEventsRatherThanTheAcknowledgement() = runTest(timeout = 5.seconds) {
        val acknowledged = CompletableDeferred<Unit>()
        val events = Channel<ModuleEvent>(Channel.UNLIMITED)
        var requests = 0
        fun nested(live: Boolean, direct: Int = 0, delay: Int = 0) =
            snapshot(live = live, directDelay = direct, delay = delay)
                .replaceFirst("\"tag\":\"Example/日本\",\"type\":\"vless\"", "\"tag\":\"Auto\",\"type\":\"urltest\"")
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse = when {
                request.path == "/policy-groups/delay" -> {
                    requests++
                    accepted("Work / 组").also { acknowledged.complete(Unit) }
                }
                else -> apiSuccess(nested(request.query["source"] != "config"))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in events) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        fun latency() = vm.state.value.run { latency(snapshot!!.groups.last().items.single()) }
        assertEquals(null, latency())
        vm.delay("Work / 组")
        val pending = vm.state.value
        assertEquals(setOf("Work / 组", "Auto", "direct", "Example/日本"), pending.testing)
        assertEquals("testing...", pending.latency(pending.snapshot!!.groups.first().items.last()))
        assertEquals("testing...", latency())
        assertFalse(pending.canTest(pending.snapshot!!.groups.last()))
        assertTrue(pending.canSelect(pending.snapshot!!.groups.first(), pending.snapshot!!.groups.first().items.first()))
        vm.delay("Auto")
        acknowledged.await()
        testScheduler.runCurrent()
        assertEquals(1, requests)
        assertEquals(pending.testing, vm.state.value.testing)
        assertEquals("testing...", latency())
        events.send(ModuleEvent("groups", apiSuccess(nested(true, direct = 18)).content))
        val done = vm.state.first { it.snapshot!!.groups.first().items.first().delay == 18 }
        assertEquals("failed", latency())
        assertTrue(done.testing.isEmpty())
        assertEquals(pending.testing, done.tested)
        events.send(ModuleEvent("groups", apiSuccess(nested(true, direct = 18, delay = 25)).content))
        vm.state.first { it.snapshot!!.groups.last().items.single().delay == 25 }
        assertEquals("25", latency())
        vm.setVisible(false)
        assertEquals(null, latency())
    }

    @Test fun blockRemainsSelectableButNeverHoldsUpDirectTest() = runTest(timeout = 5.seconds) {
        fun groups(live: Boolean, direct: Int = 0) = snapshot(
            live = live, delay = 1, directDelay = direct, delayTime = 100L + direct,
        ).replace("\"type\":\"vless\"", "\"type\":\"block\"")
        val result = CompletableDeferred<Unit>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse = when {
                request.path == "/policy-groups/delay" -> {
                    result.await()
                    accepted("Work / 组")
                }
                else -> apiSuccess(groups(request.query["source"] != "config"))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                result.await()
                consume(ModuleEvent("groups", apiSuccess(groups(true, 24)).content))
                awaitCancellation()
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        val initial = vm.state.first { it.live }
        val (selector, auto) = initial.snapshot!!.groups
        val (direct, block) = selector.items
        assertTrue(initial.canSelect(selector, block))
        assertFalse(initial.canTest(auto))
        assertTrue(initial.canTest(selector))
        assertEquals(0, block.delay)
        vm.delay(selector.tag)
        val pending = vm.state.first { it.testing.isNotEmpty() }
        assertEquals(setOf(selector.tag, direct.tag), pending.testing)
        assertEquals("testing...", pending.latency(direct))
        assertEquals(null, pending.latency(block))
        result.complete(Unit)
        val done = vm.state.first { it.testing.isEmpty() && it.snapshot!!.groups.first().items.first().delay == 24 }
        assertEquals("24", done.latency(done.snapshot!!.groups.first().items.first()))
        assertEquals(null, done.latency(block))
    }

    @Test fun unchangedNotificationCanReportAllFailedButSelectionAloneCannot() = runTest(timeout = 5.seconds) {
        val events = Channel<ModuleEvent>(Channel.UNLIMITED)
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) = when (request.path) {
                "/policy-groups/delay" -> accepted(request.text("group_tag"))
                else -> apiSuccess(snapshot(live = request.query["source"] != "config"))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in events) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        vm.delay("Auto")
        testScheduler.runCurrent()
        val selected = ModuleEvent("groups", apiSuccess(snapshot(selected = "Example/日本")).content)
        events.send(selected)
        val changed = vm.state.first { it.snapshot!!.groups.first().selected == "Example/日本" }
        assertTrue(changed.tested.isEmpty())
        assertEquals("testing...", changed.latency(changed.snapshot!!.groups.last().items.single()))
        events.send(selected)
        val failed = vm.state.first { it.tested.isNotEmpty() }
        assertEquals("failed", failed.latency(failed.snapshot!!.groups.last().items.single()))
        assertEquals(null, failed.latency(failed.snapshot!!.groups.first().items.first()))


        // 新通知未到达时，已测失败的节点也只显示加载状态。
        vm.delay("Work / 组")
        testScheduler.runCurrent()
        assertEquals("testing...", vm.state.value.run { latency(snapshot!!.groups.last().items.single()) })
        events.send(ModuleEvent("groups", apiSuccess(snapshot(selected = "Example/日本", delay = 57)).content))
        val latest = vm.state.first { it.snapshot!!.groups.last().items.single().delay == 57 }
        assertEquals("failed", latest.latency(latest.snapshot!!.groups.first().items.first()))
        assertEquals("57", latest.latency(latest.snapshot!!.groups.last().items.single()))
    }

    @Test fun oldDelayStaysHiddenUntilItsOwnResultAndOtherGroupsCanFinishEarlier() = runTest(timeout = 5.seconds) {
        val events = Channel<ModuleEvent>(Channel.UNLIMITED)
        fun groups(direct: Int, node: Int, live: Boolean = true) =
            snapshot(live = live, directDelay = direct, delay = node)
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) = when (request.path) {
                "/policy-groups/delay" -> accepted(request.text("group_tag"))
                else -> apiSuccess(groups(80, 95, request.query["source"] != "config"))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                for (event in events) consume(event)
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        fun PolicyState.labels() = snapshot!!.groups.first().items.map(::latency)
        vm.setVisible(true)
        assertEquals(listOf("80", "95"), vm.state.first { it.live }.labels())
        vm.delay("Work / 组")
        vm.delay("Auto")
        testScheduler.runCurrent()
        assertEquals(listOf("testing...", "testing..."), vm.state.value.labels())
        events.send(ModuleEvent("groups", apiSuccess(groups(80, 95)).content))
        testScheduler.runCurrent()
        assertEquals(listOf("testing...", "testing..."), vm.state.value.labels())
        events.send(ModuleEvent("groups", apiSuccess(groups(80, 34)).content))
        val partial = vm.state.first { it.snapshot!!.groups.first().items.last().delay == 34 }
        assertEquals(listOf("testing...", "34"), partial.labels())
        events.send(ModuleEvent("groups", apiSuccess(groups(0, 34)).content))
        val done = vm.state.first { it.testing.isEmpty() }
        assertEquals(listOf("failed", "34"), done.labels())
    }

    @Test fun coreChangeCancelsInflightTestAndDropsItsResults() = runTest(timeout = 5.seconds) {
        val started = CompletableDeferred<Unit>()
        val restarted = CompletableDeferred<Unit>()
        val cancelled = CompletableDeferred<Unit>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                if (request.path != "/policy-groups/delay") return apiSuccess(snapshot(live = request.query["source"] != "config"))
                try {
                    started.complete(Unit)
                    awaitCancellation()
                } finally {
                    cancelled.complete(Unit)
                }
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                restarted.await()
                consume(ModuleEvent("groups", apiSuccess(snapshot(identity = 1235, delay = 25)).content))
                awaitCancellation()
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        vm.delay("Auto")
        started.await()
        restarted.complete(Unit)
        cancelled.await()
        val current = vm.state.first { it.snapshot?.coreIdentity == 1235L }
        assertTrue(current.testing.isEmpty())
        assertFalse(current.noticeIsError)
        assertEquals(25, current.snapshot!!.groups.last().items.single().delay)
    }

    @Test fun rejectedTestKeepsLastCoreMeasurement() = runTest(timeout = 5.seconds) {
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) = when (request.path) {
                "/policy-groups/delay" -> error("unavailable")
                else -> apiSuccess(snapshot(live = request.query["source"] != "config", delay = 80, delayTime = 200))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) = awaitCancellation()
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        vm.delay("Auto")
        val state = vm.state.first { it.testing.isEmpty() }
        assertTrue(state.noticeIsError)
        assertTrue(state.tested.isEmpty())
        assertEquals("80", state.latency(state.snapshot!!.groups.last().items.single()))
    }

    @Test fun disconnectClearsTestEvenIfNoResultArrives() = runTest(timeout = 5.seconds) {
        val disconnect = CompletableDeferred<Unit>()
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest) = when (request.path) {
                "/policy-groups/delay" -> accepted("Auto")
                else -> apiSuccess(snapshot(live = request.query["source"] != "config", delay = 80))
            }
            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                disconnect.await()
                error("offline")
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        vm.state.first { it.live }
        vm.delay("Auto")
        assertTrue(vm.state.value.testing.isNotEmpty())
        disconnect.complete(Unit)
        val restored = vm.state.first { it.live && it.testing.isEmpty() }
        assertTrue(restored.tested.isEmpty())
        assertEquals("80", restored.latency(restored.snapshot!!.groups.last().items.single()))
    }

    @Test fun stoppedFirstFrameWithRevisionDoesNotNeedEitherRestRead() = runTest(timeout = 5.seconds) {
        val requests = CopyOnWriteArrayList<ApiTestRequest>()
        val stopped = snapshot(live = false).replaceFirst("{", "{\"config_revision\":\"rev1\",")
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                requests += request
                return apiSuccess(stopped)
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                consume(ModuleEvent("groups", apiSuccess(stopped).content))
                awaitCancellation()
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        val state = vm.state.first { it.stopped && !it.loading }
        assertEquals("direct", state.snapshot!!.groups.first().configuredDefault)
        testScheduler.advanceTimeBy(1000)
        assertTrue(requests.isEmpty())
    }

    @Test fun onlyInitialLoadShowsProgressAndResumeKeepsExistingCards() = runTest(timeout = 5.seconds) {
        val finish = CompletableDeferred<Unit>()
        val requests = CopyOnWriteArrayList<ApiTestRequest>()
        var reads = 0
        val transport = TestApiTransport { request ->
            requests += request
            if (request.query["source"] == "config" && ++reads > 1) {
                finish.await()
                apiSuccess(snapshot(selected = "Example/日本", live = false))
            } else {
                apiSuccess(snapshot(live = false))
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, backgroundScope)), backgroundScope)
        vm.setVisible(true)
        assertTrue(vm.state.value.loading)
        vm.state.first { !it.loading && it.stopped }
        vm.setVisible(false)
        vm.setVisible(true)
        val resumed = vm.state.first { it.stopped }
        assertFalse(resumed.loading)
        assertEquals("direct", resumed.snapshot?.groups?.first()?.configuredDefault)
        finish.complete(Unit)
        vm.state.first { it.snapshot?.groups?.first()?.configuredDefault == "Example/日本" }
        assertEquals(4, requests.size)
        assertTrue(requests.all { it.path == "/policy-groups" && !it.mutation })
        assertEquals(2, requests.count { it.query.isEmpty() })
        assertEquals(2, requests.count { it.query == mapOf("source" to "config") })
    }

    @Test fun runtimeMetadataCannotAddRemoveOrReorderConfiguredCards() {
        val direct = PolicyMember("direct", "direct")
        val local = PolicyMember("Local/node", "vless")
        val extra = PolicyMember("runtime-only", "socks", 11)
        val configured = PolicyGroup("Work", "selector", false, listOf(direct, local), configuredDefault = "direct")
        val runtime = configured.copy(type = "Selector", selectable = true, items = listOf(extra, direct.copy(delay = 32)),
            selected = extra.tag)
        val view = PolicySnapshot(listOf(configured), false, 0)
            .withRuntime(PolicySnapshot(listOf(runtime, runtime.copy(tag = "Other")), true, 1234))

        val group = view.groups.single()
        assertEquals(listOf(direct.tag, local.tag), group.items.map { it.tag })
        assertEquals(listOf(32, 0), group.items.map { it.delay })
        assertEquals(listOf(true, false), group.items.map { it.runtimeAvailable })
        assertEquals("direct", group.configuredDefault)
        assertEquals("", group.selected)
    }

    @Test fun displayNamesDoNotMergeMembersFromDifferentProviders() {
        val first = PolicyMember("First/日本/01", "vless", name = "日本/01")
        val second = PolicyMember("Second/日本/01", "trojan", name = "日本/01")
        val native = PolicyMember("Work / 组", "selector")
        val group = PolicyGroup("Proxy", "selector", true, listOf(first, second, native))

        assertEquals("日本/01", first.displayName)
        assertEquals("日本/01", second.displayName)
        assertEquals("Work / 组", native.displayName)
        assertEquals(listOf(native.tag, second.tag, first.tag), group.displayMembers(2, live = true).map { it.tag })
    }

    @Test fun delaySortUsesOnlyLivePositiveResults() {
        val original = listOf(PolicyMember("direct", "direct"), PolicyMember("B", "vless", 350),
            PolicyMember("C", "vless", 12), PolicyMember("D", "vless", -1),
            PolicyMember("deny", "block", 1), PolicyMember("block", "direct", 8))
        val group = PolicyGroup("Proxy", "selector", true, original)

        assertEquals(original, group.displayMembers(3, live = false))
        assertEquals(listOf("block", "C", "B", "direct", "D", "deny"), group.displayMembers(3, live = true).map { it.tag })
    }

    @Test fun sortingKeepsUnicodeNamesAndProviderOrderForEqualKeys() {
        val items = listOf("İ", "i", "Node", "NODE", "香港").mapIndexed { index, name ->
            PolicyMember("provider-$index", "socks", name = name)
        }
        val group = PolicyGroup("Proxy", "selector", true, items)
        val expected = listOf("i", "İ", "Node", "NODE", "香港")
        for (sort in 1..2) assertEquals(expected, group.displayMembers(sort, true).map { it.name })
        assertEquals(items, group.displayMembers(0, true))
    }

    @Test fun selectionRequiresLiveSelectorAndPublishesOnlyConfirmedResult() = runBlocking {
        val calls = CopyOnWriteArrayList<ApiTestRequest>()
        val written = CompletableDeferred<Unit>()
        val confirm = CompletableDeferred<Unit>()
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val transport = policyTransport { request ->
            calls += request
            when (request.path) {
                "/policy-groups" -> apiSuccess(snapshot(live = false))
                "/policy-groups/select" -> {
                    assertEquals("POST", request.method)
                    assertTrue(request.mutation)
                    assertEquals("1234", request.text("core_started_at_millis"))
                    assertEquals("Work / 组", request.text("group_tag"))
                    assertEquals("Example/日本", request.text("member_tag"))
                    written.complete(Unit)
                    confirm.await()
                    apiSuccess(snapshot(selected = "Example/日本"))
                }
                else -> error("Unexpected request ${request.path}")
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        try {
            vm.setVisible(true)
            withTimeout(5_000) { vm.state.first { it.live } }
            vm.select("Auto", "Example/日本")
            vm.select("Work / 组", "missing")
            vm.select("Work / 组", "Example/日本")
            withTimeout(5_000) { written.await() }
            vm.select("Work / 组", "Example/日本")
            assertEquals("direct", vm.state.value.snapshot?.groups?.first()?.selected)
            confirm.complete(Unit)
            withTimeout(5_000) {
                vm.state.first { !it.operating && it.snapshot?.groups?.first()?.selected == "Example/日本" }
            }
            assertEquals(1, calls.count { it.mutation })
            vm.setVisible(false)
            assertFalse(vm.state.value.stale)
            assertFalse(vm.state.value.live)
            assertEquals(listOf("direct", "Example/日本"), vm.state.value.snapshot?.groups?.first()?.items?.map { it.tag })
            vm.setVisible(true)
            assertFalse(vm.state.value.stale)
            assertEquals(2, vm.state.value.snapshot?.groups?.size)
        } finally {
            confirm.complete(Unit)
            scope.cancel()
        }
    }

    @Test fun lostWriteIsNotRepeatedAndDisconnectedSnapshotCannotAuthorizeOperations() = runBlocking {
        val calls = CopyOnWriteArrayList<ApiTestRequest>()
        val listening = CompletableDeferred<Unit>()
        val disconnect = CompletableDeferred<Unit>()
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val transport = object : TestApiTransport() {
            override suspend fun respond(request: ApiTestRequest): ModuleHttpResponse {
                calls += request
                return if (request.mutation) {
                    ModuleHttpResponse(502, """{"schema":1,"ok":false,"code":"policy.outcome_unknown","message":"Read back before retry","data":null}""")
                } else apiSuccess(snapshot(live = false))
            }

            override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
                consume(groupsEvent())
                listening.complete(Unit)
                disconnect.await()
                if (calls.none { it.mutation }) awaitCancellation()
                error("offline")
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        try {
            vm.setVisible(true)
            withTimeout(5_000) {
                listening.await()
                vm.state.first { it.live }
            }
            vm.select("Work / 组", "Example/日本")
            withTimeout(5_000) { vm.state.first { !it.operating && it.noticeIsError && it.notice != UiText.Empty } }
            disconnect.complete(Unit)
            withTimeout(5_000) { vm.state.first { !it.live } }
            assertFalse(vm.state.value.stale)
            assertEquals(2, vm.state.value.snapshot?.groups?.size)
            assertFalse(vm.state.value.live)
            vm.select("Work / 组", "Example/日本")
            vm.delay("Auto")
            assertEquals(1, calls.count { it.mutation })
        } finally {
            scope.cancel()
        }
    }

    @Test fun offlineDefaultAndAsyncDelayUseDifferentContracts() = runBlocking {
        val calls = CopyOnWriteArrayList<ApiTestRequest>()
        val coreStarted = CompletableDeferred<Unit>()
        val requested = CompletableDeferred<Unit>()
        val saved = AtomicReference("direct")
        val scope = CoroutineScope(coroutineContext + SupervisorJob(coroutineContext.job))
        val transport = policyTransport(beforeLive = { coreStarted.await() }) { request ->
            calls += request
            when (request.path) {
                "/policy-groups" -> apiSuccess(snapshot(live = false, selected = saved.get()))
                "/policy-groups/select" -> {
                    assertEquals("0", request.text("core_started_at_millis"))
                    assertEquals("Work / 组", request.text("group_tag"))
                    assertEquals("Example/日本", request.text("member_tag"))
                    saved.set("Example/日本")
                    apiSuccess(snapshot(live = false, selected = saved.get()))
                }
                "/policy-groups/delay" -> {
                    assertEquals("Auto", request.text("group_tag"))
                    assertEquals("1234", request.text("core_started_at_millis"))
                    requested.complete(Unit)
                    accepted("Auto")
                }
                else -> error("Unexpected request ${request.path}")
            }
        }
        val vm = PolicyViewModel(PolicyRepository(NetProxyApiClient(transport, scope)), scope)
        try {
            vm.setVisible(true)
            val stopped = withTimeout(5_000) { vm.state.first { it.stopped && !it.loading } }
            val groups = stopped.snapshot!!.groups
            val selector = groups.first()
            assertEquals("direct", stopped.selectedMember(selector))
            assertTrue(stopped.canSelect(selector, selector.items.last()))
            val pending = stopped.copy(data = stopped.data.copy(runtime = stopped.data.runtime!!.copy(canSelectOffline = false)))
            assertFalse(pending.stopped)
            assertFalse(pending.canSelect(selector, selector.items.last()))
            assertEquals("", pending.selectedMember(selector))
            assertFalse(stopped.canSelect(groups.last(), groups.last().items.single()))
            vm.delay("Auto")
            assertTrue(calls.none { it.mutation })
            vm.select(selector.tag, selector.items.last().tag)
            val updated = withTimeout(5_000) {
                vm.state.first { !it.operating && it.data.configured?.groups?.first()?.configuredDefault == "Example/日本" }
            }
            val selected = updated.snapshot!!.groups.first()
            assertEquals("Example/日本", updated.selectedMember(selected))
            assertEquals("", selected.selected)
            assertFalse(updated.live)
            assertEquals(1, calls.count { it.mutation })
            coreStarted.complete(Unit)
            withTimeout(5_000) { vm.state.first { it.live } }
            vm.delay("Auto")
            withTimeout(5_000) { requested.await() }
            assertTrue(vm.state.value.testing.isNotEmpty())
            assertEquals(1, calls.count { it.mutation })
            assertEquals(1, calls.count { it.path == "/policy-groups/delay" })
            assertEquals(0, vm.state.value.snapshot?.groups?.last()?.items?.single()?.delay)
            vm.setVisible(false)
            assertTrue(vm.state.value.testing.isEmpty())
        } finally {
            scope.cancel()
        }
    }

    private fun accepted(group: String) =
        apiSuccess("""{"core_started_at_millis":1234,"group_tag":"$group"}""", "policy.delay_requested").copy(status = 202)

    private fun groupsEvent() = ModuleEvent("groups", apiSuccess(snapshot()).content)

    private fun policyTransport(
        beforeLive: suspend () -> Unit = {},
        block: suspend (ApiTestRequest) -> ModuleHttpResponse,
    ) = object : TestApiTransport() {
        override suspend fun respond(request: ApiTestRequest) = block(request)
        override suspend fun watch(topics: Set<String>, consume: suspend (ModuleEvent) -> Unit) {
            beforeLive()
            consume(groupsEvent())
            awaitCancellation()
        }
    }

    private fun snapshot(
        selected: String = "direct",
        live: Boolean = true,
        delay: Int = 0,
        delayTime: Long = 0,
        directDelay: Int = 0,
        identity: Long = 1234,
    ) = """
        {"live":$live,"can_select_offline":${!live},"core_started_at_millis":${if (live) identity else 0},"groups":[
          {"tag":"Work / 组","type":"selector","selectable":$live,
           ${if (live) "\"selected\":\"$selected\"" else "\"configured_default\":\"$selected\""},
           "items":[{"tag":"direct","type":"direct","url_test_delay":$directDelay,"url_test_time":$delayTime},
                    {"tag":"Example/日本","type":"vless","url_test_delay":$delay,"url_test_time":$delayTime}]},
          {"tag":"Auto","type":"urltest","selectable":false,
           "items":[{"tag":"Example/日本","type":"vless","url_test_delay":$delay,"url_test_time":$delayTime}]}
        ]}
    """.trimIndent()
}
