package com.fanjv.netproxy.feature.proxy.presentation

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import com.fanjv.netproxy.shared.resources.*
import com.fanjv.netproxy.core.api.FIRST_FRAME_GRACE_MS
import com.fanjv.netproxy.core.ui.UiText
import com.fanjv.netproxy.core.ui.toUiText
import com.fanjv.netproxy.feature.proxy.data.PolicyGroup
import com.fanjv.netproxy.feature.proxy.data.PolicyMember
import com.fanjv.netproxy.feature.proxy.data.PolicyRepository
import com.fanjv.netproxy.feature.proxy.data.PolicySnapshot
import com.fanjv.netproxy.core.config.policyGroupTypes
import com.fanjv.netproxy.feature.proxy.data.withRuntime
import kotlin.time.Duration.Companion.minutes
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

class PolicyData(
    val configured: PolicySnapshot? = null,
    val runtime: PolicySnapshot? = null,
    val runtimeConfirmed: Boolean = runtime != null,
    val runtimeUnavailable: Boolean = false,
    previous: PolicyData? = null,
) {
    val snapshot: PolicySnapshot? = configured?.withRuntime(
        runtime.takeUnless { runtimeUnavailable },
        previous?.takeIf { configured === it.configured }?.snapshot,
    )

    fun copy(
        configured: PolicySnapshot? = this.configured,
        runtime: PolicySnapshot? = this.runtime,
        runtimeConfirmed: Boolean = this.runtimeConfirmed,
        runtimeUnavailable: Boolean = this.runtimeUnavailable,
    ) = PolicyData(configured, runtime, runtimeConfirmed, runtimeUnavailable,
        previous = this)
}

data class PolicyState(
    val data: PolicyData = PolicyData(),
    val stale: Boolean = false,
    val operating: Boolean = false,
    val notice: UiText = UiText.Empty,
    val noticeId: Long = 0,
    val noticeIsError: Boolean = false,
    val testing: Set<String> = emptySet(),
    val tested: Set<String> = emptySet(),
) {
    val loading: Boolean get() = data.configured == null && !stale
    val live: Boolean get() = !stale && data.runtimeConfirmed && snapshot?.live == true
    val stopped: Boolean get() = !stale && data.runtimeConfirmed && data.runtime?.live == false && data.runtime.canSelectOffline

    fun latency(member: PolicyMember): String? = when {
        !live || !member.runtimeAvailable || !member.supportsDelay -> null
        member.tag in testing -> "testing..."
        member.delay > 0 -> member.delay.toString()
        member.tag in tested -> "failed"
        else -> null
    }

    fun canTest(group: PolicyGroup?): Boolean = live && !operating && group != null && group.tag !in testing &&
        group.items.any { it.runtimeAvailable } &&
        data.runtime?.testTargets(group.tag, firstOnly = true)?.isNotEmpty() == true

    fun selectedMember(group: PolicyGroup): String =
        if (stale) "" else if (stopped && group.type == "selector") group.configuredDefault else group.selected

    fun canSelect(group: PolicyGroup, member: PolicyMember): Boolean = !operating &&
        (live && group.selectable && member.runtimeAvailable ||
            stopped && group.type == "selector" && member.type.isNotEmpty())

    val snapshot: PolicySnapshot? get() = data.snapshot
}

// 内核递归测试引用组，共享的出站按原生标签只跟踪一次。
private fun PolicySnapshot.testTargets(group: String, firstOnly: Boolean = false): Set<String> {
    val groupsByTag = groups.associateBy { it.tag }
    val visited = mutableSetOf<String>()
    val targets = mutableSetOf<String>()
    fun visit(tag: String) {
        if (!visited.add(tag)) return
        for (item in groupsByTag[tag]?.items.orEmpty()) {
            if (!item.supportsDelay) continue
            if (item.tag in groupsByTag) visit(item.tag) else targets += item.tag
            if (firstOnly && targets.isNotEmpty()) return
        }
    }
    visit(group)
    if (!firstOnly && targets.isNotEmpty()) targets += visited
    return targets
}

// 嵌套组可能先回报。未更新的旧延迟继续加载，选中项变化不算测速结果。
private fun PolicySnapshot.pendingDelays(previous: PolicySnapshot, targets: Set<String>): Set<String>? {
    val before = previous.groups.asSequence().flatMap { it.items }
        .filter { it.tag in targets && it.type !in policyGroupTypes }.associateBy { it.tag }
    var updated = false
    val pending = mutableSetOf<String>()
    for (group in groups) for (item in group.items) {
        val old = before[item.tag] ?: continue
        if (old.delay != item.delay || old.delayTime != item.delayTime) updated = true
        else if (item.delay > 0) pending += item.tag
    }
    // 全组失败时内核也会通知，但没有新的时间戳。
    if (!updated && (this != previous || pending.isNotEmpty())) return null
    return pending
}

class PolicyViewModel(
    private val repository: PolicyRepository,
    scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate),
) : ViewModel(scope) {
    private val mutable = MutableStateFlow(PolicyState())
    val state = mutable.asStateFlow()
    private class DelayTest(var targets: Set<String>, val job: Job)
    private val requested = mutableMapOf<String, DelayTest>()
    private var changes: Job? = null
    private var read: Job? = null
    private var runtimeRead: Job? = null
    private var visible = false
    private var visibilityGeneration = 0L
    private var runtimeRevision = 0L
    private var configuredEventRevision = ""

    fun setVisible(value: Boolean) {
        if (visible == value) return
        visible = value
        visibilityGeneration++
        if (!value) {
            cancelTest()
            changes?.cancel()
            read?.cancel()
            runtimeRead?.cancel()
            mutable.update { it.copy(data = it.data.copy(runtimeConfirmed = false), testing = emptySet()) }
            return
        }
        val cold = mutable.value.data.configured == null
        if (!cold) {
            // 恢复前台时不能单靠同一会话重放的旧帧确认选中状态。
            refreshConfig()
            refreshRuntime()
        }
        val events = repository.changes(fresh = !cold)
        changes = viewModelScope.launch {
            val fallback = if (cold) launch {
                kotlinx.coroutines.delay(FIRST_FRAME_GRACE_MS)
                refreshConfig()
                refreshRuntime()
            } else null
            events.collect { result ->
                fallback?.cancel()
                val snapshot = result.getOrNull()
                val revision = snapshot?.configRevision.orEmpty()
                val current = mutable.value
                // 超大事件回读的运行快照不含配置版本，不能把连续两次空版本当成同一份配置。
                val unconfirmed = current.data.configured == null || (snapshot != null && revision.isEmpty())
                if (revision != configuredEventRevision || current.stale || (unconfirmed && read?.isActive != true)) {
                    configuredEventRevision = revision
                    if (snapshot != null && !snapshot.live && snapshot.coreIdentity == 0L && revision.isNotEmpty() &&
                        current.data.runtime?.live != true && !current.operating
                    ) {
                        // 停服事件已携带该版本的完整配置，不再重复请求 source=config。
                        read?.cancel()
                        mutable.update { it.copy(data = it.data.copy(configured = snapshot), stale = false) }
                    } else {
                        refreshConfig()
                    }
                }
                if (snapshot != null && (snapshot.live || mutable.value.data.runtime?.live != true)) {
                    runtimeRead?.cancel()
                    runtimeRevision++
                    applyRuntime(snapshot, notified = true)
                } else {
                    cancelTest()
                    mutable.update { it.copy(data = it.data.copy(runtimeConfirmed = false), testing = emptySet()) }
                    refreshRuntime()
                }
            }
        }
    }

    private fun refreshConfig() {
        if (!visible || mutable.value.operating) return
        read?.cancel()
        read = viewModelScope.launch {
            try {
                val snapshot = repository.snapshot()
                ensureActive()
                mutable.update { it.copy(data = it.data.copy(configured = snapshot), stale = false) }
            } catch (error: CancellationException) {
                throw error
            } catch (_: Exception) {
                ensureActive()
                mutable.update { it.copy(stale = true) }
            }
        }
    }

    private fun refreshRuntime() {
        if (!visible || mutable.value.operating) return
        runtimeRead?.cancel()
        val revision = runtimeRevision
        runtimeRead = viewModelScope.launch {
            try {
                val snapshot = repository.runtimeSnapshot()
                ensureActive()
                if (revision == runtimeRevision) applyRuntime(snapshot)
            } catch (error: CancellationException) {
                throw error
            } catch (_: Exception) {
                ensureActive()
                if (revision == runtimeRevision && !mutable.value.data.runtimeConfirmed) markRuntimeUnavailable()
            }
        }
    }

    private fun applyRuntime(snapshot: PolicySnapshot, notified: Boolean = false) {
        val current = mutable.value
        val previous = current.data.runtime
        val sameCore = snapshot.live && previous?.coreIdentity == snapshot.coreIdentity
        if (!sameCore) cancelTest()
        var tested = if (sameCore) current.tested else emptySet()
        if (notified && previous != null && requested.isNotEmpty()) {
            requested.values.removeAll { request ->
                val pending = snapshot.pendingDelays(previous, request.targets) ?: return@removeAll false
                tested += request.targets - pending
                request.targets = pending
                if (pending.isEmpty()) request.job.cancel()
                pending.isEmpty()
            }
        }
        val testing = activeTests()
        if (current.data.runtimeConfirmed && previous == snapshot && tested == current.tested && testing == current.testing) return
        mutable.value = current.copy(
            data = current.data.copy(runtime = snapshot, runtimeConfirmed = true, runtimeUnavailable = false),
            tested = tested,
            testing = testing,
        )
    }

    private fun activeTests(): Set<String> = if (requested.isEmpty()) emptySet() else buildSet {
        for ((group, test) in requested) {
            add(group)
            addAll(test.targets)
        }
    }

    private fun cancelTest() {
        requested.values.forEach { it.job.cancel() }
        requested.clear()
    }

    private fun markRuntimeUnavailable() {
        cancelTest()
        mutable.update {
            it.copy(data = it.data.copy(runtimeConfirmed = false, runtimeUnavailable = true), testing = emptySet())
        }
    }

    fun delay(group: String) {
        val current = mutable.value
        if (!visible || !current.canTest(current.snapshot?.groups?.find { it.tag == group })) return
        val runtime = current.data.runtime ?: return
        val targets = runtime.testTargets(group)
        val job = viewModelScope.launch(start = CoroutineStart.LAZY) {
            try {
                repository.delay(runtime.coreIdentity, group)
                // 202 只表示受理。groups 通知会取消此任务；仅在通知丢失时兜底。
                kotlinx.coroutines.delay(2.minutes)
                postNotice(UiText.SharedResource(Res.string.node_delay_timeout), isError = true)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                ensureActive()
                postNotice(error.toUiText(), isError = true)
            }
            requested.remove(group)
            mutable.update { it.copy(testing = activeTests()) }
        }
        requested[group] = DelayTest(targets, job)
        mutable.update { it.copy(testing = activeTests(), notice = UiText.Empty) }
        job.start()
    }

    fun deleteGroup(tag: String, type: String) {
        val current = mutable.value
        if (type !in policyGroupTypes ||
            current.data.configured?.groups?.none { it.tag == tag && it.type == type } != false
        ) return
        updateGroups {
            repository.deleteGroup(tag, type)
            UiText.Empty
        }
    }

    fun createSubscriptionGroups(suffix: String) = updateGroups {
        val count = repository.createSubscriptionGroups(suffix)
        if (count == 0) UiText.SharedResource(Res.string.policy_subscription_groups_none)
        else UiText.SharedResource(Res.string.policy_subscription_groups_created, listOf(count))
    }

    private fun updateGroups(change: suspend () -> UiText) {
        if (!visible || mutable.value.stale || mutable.value.operating) return
        read?.cancel()
        mutable.update { it.copy(operating = true, notice = UiText.Empty) }
        viewModelScope.launch {
            try {
                val message = change()
                ensureActive()
                if (message != UiText.Empty) postNotice(message)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                ensureActive()
                postNotice(error.toUiText(), isError = true)
            } finally {
                mutable.update { it.copy(operating = false) }
                refreshConfig()
            }
        }
    }

    fun select(group: String, member: String) {
        val current = mutable.value
        val snapshot = current.snapshot ?: return
        if (!visible) return
        val target = snapshot.groups.firstOrNull { it.tag == group } ?: return
        val item = target.items.firstOrNull { it.tag == member } ?: return
        if (!current.canSelect(target, item) ||
            (current.selectedMember(target) == member && target.configuredDefault == member)
        ) return
        val generation = visibilityGeneration
        read?.cancel()
        runtimeRead?.cancel()
        mutable.update { it.copy(operating = true, notice = UiText.Empty) }
        viewModelScope.launch {
            try {
                val confirmed = repository.select(snapshot.coreIdentity, group, member)
                ensureActive()
                if (visible && generation == visibilityGeneration) {
                    val latest = mutable.value
                    if (!confirmed.live && latest.stopped) {
                        mutable.update { it.copy(data = it.data.copy(configured = confirmed)) }
                    } else if (confirmed.live && confirmed.coreIdentity == snapshot.coreIdentity &&
                        latest.data.runtime?.coreIdentity == confirmed.coreIdentity && latest.data.runtimeConfirmed
                    ) {
                        runtimeRevision++
                        applyRuntime(confirmed)
                    }
                }
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                ensureActive()
                postNotice(error.toUiText(), isError = true)
            } finally {
                mutable.update { it.copy(operating = false) }
                refreshConfig()
                if (!mutable.value.data.runtimeConfirmed) refreshRuntime()
            }
        }
    }

    private fun postNotice(message: UiText, isError: Boolean = false) =
        mutable.update { it.copy(notice = message, noticeId = it.noticeId + 1, noticeIsError = isError) }

    fun clearNotice() = mutable.update { it.copy(notice = UiText.Empty) }
}
