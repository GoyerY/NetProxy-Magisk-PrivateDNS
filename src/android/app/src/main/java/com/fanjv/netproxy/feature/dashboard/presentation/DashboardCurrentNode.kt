package com.fanjv.netproxy.feature.dashboard.presentation

import com.fanjv.netproxy.feature.proxy.data.PolicyGroup
import com.fanjv.netproxy.feature.proxy.presentation.PolicyState
import com.fanjv.netproxy.feature.proxy.presentation.displayName

/** 首页展示的当前连接节点信息。 */
internal data class DashboardCurrentNode(
    val name: String,
    val viaGroups: List<String> = emptyList(),
) {
    val summary: String
        get() = if (viaGroups.isEmpty()) name else "$name · ${viaGroups.joinToString(" / ")}"
}

/**
 * 从已确认的运行态策略组快照解析当前实际连接的节点。
 * 停止态或运行态未确认时返回 null，不将配置默认值当作当前连接。
 */
internal fun resolveDashboardCurrentNode(
    serviceReady: Boolean,
    policyState: PolicyState?,
): DashboardCurrentNode? {
    if (!serviceReady || policyState == null || !policyState.live) return null
    val groups = policyState.snapshot?.groups.orEmpty()
    if (groups.isEmpty()) return null

    val entryGroup = groups.firstOrNull { it.tag.equals("Proxy", ignoreCase = true) }
        ?: groups.firstOrNull { it.type.equals("selector", ignoreCase = true) }
        ?: groups.first()

    return resolveNodeChain(entryGroup, groups.associateBy { it.tag })
}

private fun resolveNodeChain(
    start: PolicyGroup,
    groupsByTag: Map<String, PolicyGroup>,
): DashboardCurrentNode? {
    val visited = HashSet<String>()
    val viaGroups = ArrayList<String>()
    var current = start

    while (visited.add(current.tag)) {
        val selectedTag = current.selected.trim()
        if (selectedTag.isEmpty()) return null

        val member = current.items.firstOrNull { it.tag == selectedTag }
        val displayName = member?.displayName?.ifBlank { selectedTag } ?: selectedTag
        val nextGroup = groupsByTag[selectedTag]

        if (nextGroup != null && nextGroup.tag !in visited && nextGroup.selected.isNotBlank()) {
            viaGroups.add(displayName)
            current = nextGroup
        } else {
            return DashboardCurrentNode(name = displayName, viaGroups = viaGroups)
        }
    }
    return null
}
