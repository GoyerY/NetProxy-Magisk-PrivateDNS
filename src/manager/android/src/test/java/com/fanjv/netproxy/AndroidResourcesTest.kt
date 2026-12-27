package com.fanjv.netproxy

import java.io.File
import kotlin.test.Test
import kotlin.test.assertEquals

class AndroidResourcesTest {
    @Test fun defaultLocaleMatchesSharedResources() {
        assertEquals("unqualifiedResLocale=en", File("src/main/res/resources.properties").readText().trim())
    }
}
