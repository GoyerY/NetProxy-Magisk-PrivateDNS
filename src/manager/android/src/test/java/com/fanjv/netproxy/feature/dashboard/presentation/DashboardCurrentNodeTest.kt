package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.feature.proxy.data.PolicyGroup
import com.fanjv.netproxy.feature.proxy.data.PolicyMember
import com.fanjv.netproxy.feature.proxy.data.PolicySnapshot
import com.fanjv.netproxy.feature.proxy.presentation.PolicyData
import com.fanjv.netproxy.feature.proxy.presentation.PolicyState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class DashboardCurrentNodeTest {
    @Test
    fun returnsNullWhenServiceNotReadyOrRuntimeUnconfirmed() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Proxy",
                    type = "selector",
                    selectable = true,
                    selected = "sub::hk-1",
                    configuredDefault = "sub::hk-1",
                    items = listOf(PolicyMember(tag = "sub::hk-1", type = "vmess", name = "香港 01")),
                )
            )
        )

        assertNull(resolveDashboardCurrentNode(serviceReady = false, policyState = state))
        assertNull(resolveDashboardCurrentNode(serviceReady = true, policyState = null))
        assertNull(resolveDashboardCurrentNode(serviceReady = true, policyState = state.copy(data = state.data.copy(runtimeConfirmed = false))))
        assertNull(resolveDashboardCurrentNode(serviceReady = true, policyState = state.copy(stale = true)))
        assertNull(
            resolveDashboardCurrentNode(
                serviceReady = true,
                policyState = state.copy(data = state.data.copy(runtime = state.data.runtime?.copy(live = false))),
            )
        )
    }

    @Test
    fun resolvesDirectSelectionUsingDisplayName() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Proxy",
                    type = "selector",
                    selectable = true,
                    selected = "sub1::hk-01",
                    items = listOf(
                        PolicyMember(tag = "Auto", type = "urltest", name = "Auto"),
                        PolicyMember(tag = "sub1::hk-01", type = "vless", name = "香港 01"),
                    ),
                )
            )
        )

        val current = resolveDashboardCurrentNode(serviceReady = true, policyState = state)

        assertEquals(DashboardCurrentNode(name = "香港 01"), current)
        assertEquals("香港 01", current?.summary)
    }

    @Test
    fun resolvesNestedGroupsToFinalNode() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Proxy",
                    type = "selector",
                    selectable = true,
                    selected = "Airport (Select)",
                    items = listOf(
                        PolicyMember(tag = "Airport (Select)", type = "selector", name = "Airport (Select)"),
                        PolicyMember(tag = "direct", type = "direct", name = "direct"),
                    ),
                ),
                PolicyGroup(
                    tag = "Airport (Select)",
                    type = "selector",
                    selectable = true,
                    selected = "Auto",
                    items = listOf(
                        PolicyMember(tag = "Auto", type = "urltest", name = "Auto"),
                    ),
                ),
                PolicyGroup(
                    tag = "Auto",
                    type = "urltest",
                    selectable = false,
                    selected = "airport::jp-02",
                    items = listOf(
                        PolicyMember(tag = "airport::jp-02", type = "trojan", name = "日本 02"),
                    ),
                ),
            )
        )

        val current = resolveDashboardCurrentNode(serviceReady = true, policyState = state)

        assertEquals(
            DashboardCurrentNode(name = "日本 02", viaGroups = listOf("Airport (Select)", "Auto")),
            current,
        )
        assertEquals("日本 02 · Airport (Select) / Auto", current?.summary)
    }

    @Test
    fun keepsSubgroupNameWhenSubgroupHasNoSelectionYet() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Proxy",
                    type = "selector",
                    selectable = true,
                    selected = "Auto",
                    items = listOf(PolicyMember(tag = "Auto", type = "urltest", name = "Auto")),
                ),
                PolicyGroup(
                    tag = "Auto",
                    type = "urltest",
                    selectable = false,
                    selected = "",
                    items = listOf(PolicyMember(tag = "sub::sg-1", type = "vmess", name = "新加坡 01")),
                ),
            )
        )

        val current = resolveDashboardCurrentNode(serviceReady = true, policyState = state)

        assertEquals(DashboardCurrentNode(name = "Auto"), current)
    }

    @Test
    fun fallsBackToFirstSelectorWhenProxyGroupIsAbsent() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Auto",
                    type = "urltest",
                    selectable = false,
                    selected = "sub::us-1",
                    items = listOf(PolicyMember(tag = "sub::us-1", type = "vless", name = "美国 01")),
                ),
                PolicyGroup(
                    tag = "Main",
                    type = "selector",
                    selectable = true,
                    selected = "sub::jp-1",
                    items = listOf(PolicyMember(tag = "sub::jp-1", type = "vless", name = "日本 01")),
                ),
            )
        )

        val current = resolveDashboardCurrentNode(serviceReady = true, policyState = state)

        assertEquals(DashboardCurrentNode(name = "日本 01"), current)
    }

    @Test
    fun guardsAgainstCyclicPolicyGroups() {
        val state = livePolicyState(
            groups = listOf(
                PolicyGroup(
                    tag = "Proxy",
                    type = "selector",
                    selectable = true,
                    selected = "Sub",
                    items = listOf(PolicyMember(tag = "Sub", type = "selector", name = "Sub")),
                ),
                PolicyGroup(
                    tag = "Sub",
                    type = "selector",
                    selectable = true,
                    selected = "Proxy",
                    items = listOf(PolicyMember(tag = "Proxy", type = "selector", name = "Proxy")),
                ),
            )
        )

        val current = resolveDashboardCurrentNode(serviceReady = true, policyState = state)

        assertEquals(DashboardCurrentNode(name = "Proxy", viaGroups = listOf("Sub")), current)
    }

    private fun livePolicyState(groups: List<PolicyGroup>): PolicyState {
        val configured = PolicySnapshot(
            groups = groups.map { it.copy(selected = "") },
            live = false,
            coreIdentity = 0L,
        )
        val runtime = PolicySnapshot(
            groups = groups,
            live = true,
            coreIdentity = 12345L,
        )
        return PolicyState(
            data = PolicyData(
                configured = configured,
                runtime = runtime,
                runtimeConfirmed = true,
            ),
        )
    }
}
