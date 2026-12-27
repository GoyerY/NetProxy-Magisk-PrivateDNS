package com.fanjv.netproxy.core.ui.component

import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.ImageComposeScene
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.PointerButton
import androidx.compose.ui.input.pointer.PointerEventType
import com.fanjv.netproxy.core.ui.theme.AppThemeDefaults
import com.fanjv.netproxy.core.ui.theme.NetProxyTheme
import kotlin.test.Test
import kotlin.test.assertEquals

@OptIn(ExperimentalComposeUiApi::class)
class AppContentCardTest {
    @Test
    fun secondaryClickOnlyInvokesLongPress() {
        val actions = mutableListOf<String>()
        val scene = ImageComposeScene(320, 84) {
            NetProxyTheme(false, 0, AppThemeDefaults.paletteStyle, AppThemeDefaults.colorSpec) {
                AppContentCard(
                    modifier = Modifier.fillMaxSize(),
                    onClick = { actions += "select" },
                    onLongPress = { actions += "menu" },
                ) {}
            }
        }
        try {
            scene.render().close()
            val center = Offset(160f, 42f)
            for (button in listOf(PointerButton.Secondary, PointerButton.Primary, PointerButton.Secondary)) {
                scene.sendPointerEvent(PointerEventType.Press, center, button = button)
                scene.sendPointerEvent(PointerEventType.Release, center, button = button)
                scene.render(System.nanoTime()).close()
            }
            assertEquals(listOf("menu", "select", "menu"), actions)
        } finally {
            scene.close()
        }
    }
}
