package com.fanjv.netproxy.feature.catalog.presentation.subscriptions

import com.fanjv.netproxy.feature.catalog.model.CatalogGroupSummary
import com.fanjv.netproxy.feature.catalog.model.SubscriptionProgress
import com.fanjv.netproxy.feature.catalog.model.SubscriptionUsage
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SubscriptionUpdateStatusTest {
    @Test fun badgeIsReservedForUpdatesThatNeedAttention() {
        val empty = CatalogGroupSummary(id = "fixture", name = "Fixture", type = "subscription")
        val updated = empty.copy(lastSuccessAt = "2026-01-01T00:00:00Z")
        val failed = updated.copy(lastError = "download failed")
        val expiring = updated.copy(usage = SubscriptionUsage(expire = 10))
        val expired = expiring.copy(expired = true)

        assertNull(subscriptionBadge(updated))
        assertNull(subscriptionBadge(expiring))
        assertNull(subscriptionBadge(empty.copy(type = "local")))
        assertEquals(SubscriptionUpdateStatus.NeverUpdated, subscriptionBadge(empty))
        assertEquals(SubscriptionUpdateStatus.Expired, subscriptionBadge(expired))
        assertEquals(SubscriptionUpdateStatus.Failed, subscriptionBadge(failed.copy(expired = true)))
        assertEquals(
            SubscriptionUpdateStatus.Updating,
            subscriptionBadge(failed.copy(progress = SubscriptionProgress(stage = "download"))),
        )
    }
}
