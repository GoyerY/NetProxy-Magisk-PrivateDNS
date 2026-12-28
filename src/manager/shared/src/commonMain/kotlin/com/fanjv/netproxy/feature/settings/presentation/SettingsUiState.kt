package com.fanjv.netproxy.feature.settings.presentation

import androidx.compose.runtime.Immutable
import com.fanjv.netproxy.core.ui.UiText
import com.fanjv.netproxy.feature.settings.model.DnsStrategy
import com.fanjv.netproxy.feature.settings.model.WifiPolicySettings

@Immutable
data class SettingsUiState(
    val hasLoaded: Boolean = false,
    val autoStartEnabled: Boolean = false,
    val dnsStrategy: DnsStrategy? = null,
    val isSavingDns: Boolean = false,
    val wifi: WifiPolicySettings = WifiPolicySettings(),
    val isLoading: Boolean = false,
    val isSavingWifi: Boolean = false,
    val isSavingAutoStart: Boolean = false,
    val hasPendingWifi: Boolean = false,
    val requiresReload: Boolean = false,
    val error: UiText = UiText.Empty
) {
    val isSaving: Boolean get() = isSavingWifi || isSavingAutoStart || isSavingDns
}
