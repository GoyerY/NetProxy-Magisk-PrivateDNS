package com.fanjv.netproxy.core.ui

import com.fanjv.netproxy.core.api.ModuleApiException
import com.fanjv.netproxy.shared.resources.*
import kotlinx.coroutines.CancellationException
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith

class UiTextTest {
    @Test fun apiErrorsPreferLocalizedMessagesOverTransportDetails() {
        for ((code, id) in listOf(
            "api.unauthorized" to Res.string.module_key_rejected,
            "api.timeout" to Res.string.error_timeout,
            "config.conflict" to Res.string.inbound_conflict,
        )) {
            assertEquals(UiText.SharedResource(id), ModuleApiException(code, "raw detail").toUiText())
        }
    }

    @Test fun unknownFailuresKeepDetailsAndCancellationIsNotAnError() {
        assertEquals(UiText.Plain("detail"), ModuleApiException("unknown", "detail").toUiText())
        assertEquals(UiText.SharedResource(Res.string.error_generic), Exception(" ").toUiText())
        assertFailsWith<CancellationException> { CancellationException().toUiText() }
    }
}
