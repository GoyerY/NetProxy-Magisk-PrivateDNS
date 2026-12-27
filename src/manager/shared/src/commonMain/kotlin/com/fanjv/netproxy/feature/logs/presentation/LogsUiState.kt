package com.fanjv.netproxy.feature.logs.presentation

import androidx.compose.runtime.Immutable
import com.fanjv.netproxy.feature.logs.data.LogItem
import com.fanjv.netproxy.feature.logs.data.LogLevel
import com.fanjv.netproxy.feature.logs.data.LogType

@Immutable
data class LogContent(
    val entries: List<LogItem> = emptyList(),
    val loading: Boolean = true,
    val error: String = "",
) {
    fun filtered(level: LogLevel?): List<LogItem> =
        if (level == null) entries else entries.filter { it.level == level }
}

@Immutable
data class LogsUiState(
    val service: LogContent = LogContent(),
    val kernel: LogContent = LogContent(),
) {
    operator fun get(type: LogType): LogContent = if (type == LogType.SERVICE) service else kernel
    fun with(type: LogType, content: LogContent): LogsUiState =
        if (type == LogType.SERVICE) copy(service = content) else copy(kernel = content)
}
