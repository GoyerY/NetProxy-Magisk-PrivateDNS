package com.fanjv.netproxy.feature.settings.presentation

import com.fanjv.netproxy.core.ui.UiText
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.fanjv.netproxy.core.ui.component.*
import com.fanjv.netproxy.core.ui.component.AppTopAppBar as TopAppBar
import com.fanjv.netproxy.feature.settings.model.DnsStrategy
import com.fanjv.netproxy.navigation.LocalNavigator
import com.fanjv.netproxy.navigation.Route
import com.fanjv.netproxy.shared.resources.*
import org.jetbrains.compose.resources.StringResource
import org.jetbrains.compose.resources.stringResource
import top.yukonga.miuix.kmp.basic.Icon
import top.yukonga.miuix.kmp.basic.MiuixScrollBehavior
import top.yukonga.miuix.kmp.basic.Scaffold
import top.yukonga.miuix.kmp.blur.layerBackdrop
import top.yukonga.miuix.kmp.icon.MiuixIcons
import top.yukonga.miuix.kmp.icon.symbol.*
import top.yukonga.miuix.kmp.preference.ArrowPreference
import top.yukonga.miuix.kmp.symbol.VariableSymbol
import top.yukonga.miuix.kmp.symbol.toImageVector
import top.yukonga.miuix.kmp.theme.MiuixTheme.colorScheme
import top.yukonga.miuix.kmp.utils.scrollEndHaptic

@Composable
fun SettingsScreen(bottomPadding: Dp = 0.dp) {
    val capabilities = LocalHostAvailability.current?.capabilities
    SettingsList(stringResource(Res.string.settings), bottomBar = bottomPadding) {
        groupedCardSection(
            keyPrefix = "settings_entries",
            title = { stringResource(Res.string.settings_section_proxy) },
            titleTopPadding = firstSectionTitleTopPadding,
            items = listOfNotNull(
                settingsItem("inbound", Route.InboundSettings, MiuixIcons.Symbol.Router,
                    Res.string.inbound_settings, if (capabilities?.tunOnly == true) Res.string.tun_settings else Res.string.inbound_settings_summary),
                settingsItem("routing", Route.RoutingRules, MiuixIcons.Symbol.MindMap,
                    Res.string.routing_rules, Res.string.routing_rules_summary),
                if (capabilities?.networkMatching == true) settingsItem("network", Route.NetworkMatching, MiuixIcons.Symbol.Wlan,
                    Res.string.network_matching, Res.string.network_matching_summary) else null,
                settingsItem("advanced", Route.AdvancedSettings, MiuixIcons.Symbol.Tune,
                    Res.string.settings_advanced, Res.string.settings_advanced_summary),
            ),
        )
        groupedCardSection("settings_activity", { stringResource(Res.string.activity_section) }, listOf(
            settingsItem("requests", Route.Requests, MiuixIcons.Symbol.Link,
                Res.string.activity_requests, Res.string.activity_requests_hint),
            settingsItem("usage", Route.Usage, MiuixIcons.Symbol.GlobalVpn,
                Res.string.activity_usage, Res.string.activity_usage_hint),
        ))
        groupedCardSection("settings_general", { stringResource(Res.string.settings_section_general) }, listOf(
            settingsItem("module", Route.ModuleSettings, MiuixIcons.Symbol.Settings,
                Res.string.module_management, Res.string.module_management_summary),
            settingsItem("theme", Route.ThemeSettings, MiuixIcons.Symbol.Theme, Res.string.settings_theme),
        ))
        groupedCardSection("settings_support", { stringResource(Res.string.settings_section_support) }, listOf(
            settingsItem("logs", Route.Logs, MiuixIcons.Symbol.Document, Res.string.logs),
            settingsItem("about", Route.About, MiuixIcons.Symbol.Info, Res.string.about),
        ))
    }
}

@Composable
internal fun AdvancedSettingsScreen(viewModel: SettingsViewModel, back: () -> Unit) {
    LaunchedEffect(viewModel) { viewModel.loadDns() }
    SettingsList(stringResource(Res.string.settings_advanced), back) {
        groupedCardSection("tailnet", { stringResource(Res.string.settings_section_tailnet) }, listOf(
            settingsItem("tailscale", Route.Tailscale, MiuixIcons.Symbol.MoreConnections,
                Res.string.tailnet_title, Res.string.tailnet_summary),
        ), titleTopPadding = firstSectionTitleTopPadding)
        groupedCardSection("protocol", { stringResource(Res.string.settings_section_protocol) }, listOf(
            CardItem("dns") { DnsStrategyPreference(viewModel) },
        ))
        groupedCardSection("kernel", { stringResource(Res.string.settings_section_kernel) }, listOf(
            settingsItem("kernel", Route.KernelSettings, MiuixIcons.Symbol.Processor,
                Res.string.kernel_settings, Res.string.kernel_settings_summary),
        ))
    }
}

@Composable
private fun DnsStrategyPreference(viewModel: SettingsViewModel) {
    val state by viewModel.state.collectAsStateWithLifecycle()
    val title = stringResource(Res.string.dns_strategy)
    val icon = @Composable { SettingsIcon(MiuixIcons.Symbol.GlobalVpn) }
    if (state.error != UiText.Empty) {
        ArrowPreference(title = title, startAction = icon, summary = stringResource(Res.string.dns_strategy_retry),
            onClick = viewModel::loadDns)
        return
    }
    val strategy = state.dnsStrategy
    AppDropdown(
        title = title, startAction = icon, summary = stringResource(Res.string.dns_strategy_hint),
        items = if (strategy == null) listOf("…") else DnsStrategy.entries.map {
            stringResource(when (it) {
                DnsStrategy.IPv4Only -> Res.string.dns_ipv4_only
                DnsStrategy.PreferIPv4 -> Res.string.dns_prefer_ipv4
                DnsStrategy.PreferIPv6 -> Res.string.dns_prefer_ipv6
                DnsStrategy.IPv6Only -> Res.string.dns_ipv6_only
                DnsStrategy.Default -> Res.string.dns_core_default
            })
        },
        selectedIndex = strategy?.ordinal ?: 0,
        enabled = strategy != null && !state.isLoading && !state.isSavingDns,
        onSelectedIndexChange = { viewModel.setDnsStrategy(DnsStrategy.entries[it]) },
    )
}

@Composable
private fun SettingsIcon(icon: VariableSymbol) {
    Icon(icon.toImageVector(), contentDescription = null,
        modifier = Modifier.padding(end = 6.dp), tint = colorScheme.onBackground)
}

private fun settingsItem(
    key: String,
    route: Route,
    icon: VariableSymbol,
    title: StringResource,
    summary: StringResource? = null,
) = CardItem(key) {
    val navigator = LocalNavigator.current
    ArrowPreference(
        title = stringResource(title),
        summary = summary?.let { stringResource(it) },
        startAction = { SettingsIcon(icon) },
        onClick = { navigator.push(route) },
    )
}

@Composable
internal fun SettingsList(
    title: String, back: (() -> Unit)? = null, snackbar: @Composable () -> Unit = {},
    actions: @Composable () -> Unit = {}, tabs: @Composable () -> Unit = {},
    listState: LazyListState = rememberLazyListState(),
    bottomBar: Dp = 0.dp,
    verticalArrangement: Arrangement.Vertical = Arrangement.Top,
    content: LazyListScope.() -> Unit,
) {
    val scrollBehavior = MiuixScrollBehavior()
    val backdrop = rememberBlurBackdrop()
    Scaffold(
        snackbarHost = snackbar,
        topBar = {
            BlurredBar(backdrop) {
                TopAppBar(
                    title = title,
                    navigationIcon = { if (back != null) BackIconButton(onClick = back) },
                    actions = { actions() },
                    bottomContent = tabs,
                    scrollBehavior = scrollBehavior,
                    isContentScrolled = { listState.canScrollBackward },
                )
            }
        },
        contentWindowInsets = WindowInsets.systemBars.only(WindowInsetsSides.Horizontal)
    ) { innerPadding ->
        Box(modifier = if (backdrop != null) Modifier.layerBackdrop(backdrop) else Modifier) {
            LazyColumn(
                state = listState,
                modifier = Modifier
                    .fillMaxHeight()
                    .scrollEndHaptic()
                    .appBarOverscroll(scrollBehavior)
                    .nestedScroll(scrollBehavior.nestedScrollConnection)
                    .padding(horizontal = 12.dp),
                contentPadding = innerPadding.pageListPadding(bottomBar),
                verticalArrangement = verticalArrangement,
                overscrollEffect = null,
                content = content,
            )
        }
    }
}
