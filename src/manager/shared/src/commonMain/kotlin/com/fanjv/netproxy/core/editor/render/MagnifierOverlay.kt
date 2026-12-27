// 改编自 YuKongA/Scripta（Apache-2.0），由 NETPROXY 修改。
package com.fanjv.netproxy.core.editor.render

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.computedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.dropShadow
import androidx.compose.ui.draw.innerShadow
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.shadow.Shadow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Popup
import androidx.compose.ui.window.PopupProperties
import com.fanjv.netproxy.core.editor.EditorColors
import com.fanjv.netproxy.core.editor.EditorEngine
import com.fanjv.netproxy.core.editor.highlight.HighlightCache
import kotlin.math.roundToInt

// 放大镜（圆角胶囊）几何常量：固定物理尺寸（dp），内容按 [MAGNIFIER_SCALE] 放大。真机可再调。
private val MAGNIFIER_WIDTH = 132.dp   // 胶囊宽
private val MAGNIFIER_HEIGHT = 82.dp   // 胶囊高（角半径 = 高/2 → 两端半圆）
private val MAGNIFIER_GAP = 22.dp      // 胶囊底与光标顶的间距（浮在其上、指尖不遮）
private val MAGNIFIER_MARGIN = 8.dp    // 窗口边缘留白（胶囊贴边钳住不出界，含上浮到窗口顶时）
private val MAGNIFIER_POPUP_PAD = 30.dp // 胶囊四周留白：须 ≥ 悬浮投影的模糊+下沉 falloff，否则淡入淡出时投影软边被最外 alpha 层的离屏缓冲硬裁
private val MAGNIFIER_BORDER = 1.dp
private val MAGNIFIER_SHAPE = RoundedCornerShape(percent = 50)

private const val MAGNIFIER_SCALE = 1.4f

// 悬浮投影（真·dropShadow，画在玻璃层之下）：比旧的画在玻璃内的小阴影更大更柔更沉 → 放大镜浮得更高、更像悬空水珠。
private val MAGNIFIER_DROP_RADIUS = 14.dp
private val MAGNIFIER_DROP_DY = 5.dp
private const val MAGNIFIER_DROP_ALPHA = 0.30f

// 液态玻璃边（折射+色散，无模糊）参数——见 [magnifierGlassRenderEffect]。Android 13+ 生效，可再调。
private val MAGNIFIER_REFRACTION_HEIGHT = 16.dp // 折射带自胶囊边缘向内的深度
private val MAGNIFIER_REFRACTION_AMOUNT = 10.dp // 边缘最大折射位移
private const val MAGNIFIER_DISPERSION = 0.15f  // 色散强度（0=无、越大彩边越明显）
private const val MAGNIFIER_DEPTH_EFFECT = 1f    // 折射方向向「从中心的径向」混合的强度：0=纯边缘法线(平)、1=域向(鼓起玻璃感)。


/** 当帧放大镜几何：光标屏幕位置、连续参考点、胶囊矩形——[MagnifierOverlay] 的 graphicsLayer（算玻璃边矩形）与 draw 共用，保证对齐。 */
private class LoupeGeom(
    val cLine: Int,
    val col: Int,
    val caretX: Float,
    val caretTopY: Float,
    val caretBotY: Float,
    val refX: Float,
    val refY: Float,
    val cx: Float,
    val cyc: Float,
    val rect: Rect,
    val radius: Float,
)

/**
 * 移动光标 / 选区端点手柄时的放大镜层，叠在 [EditorCanvas]/[CursorOverlay] 之上（[active] 为真才画，松手即空）。
 * 圆角胶囊内**重绘**光标附近数行 + 光标线，绕光标点按 [MAGNIFIER_SCALE] 放大——非位图快照（会糊；本项目缩放亦
 * 否决位图放大）。坐标系与 [EditorCanvas] 完全一致（textX = gutter+pad−sX、drawText(layoutFor(line))），只是外面套一层
 * 「绕参考点缩放 + 平移到胶囊中心」的 withTransform 并裁到胶囊形。
 *
 * **两轴都用连续手指位置（[dragPos]）而非离散光标**：光标只落在字符/行边界、按格跳，若胶囊/内容以 caretX/caretMidY 为
 * 参考会跟着跳；改以逐帧手指 (x,y) 为参考（y 已含 grabDy ≈ 光标中心）→ 胶囊与放大内容两轴平滑跟手，光标线仍画在离散
 * caretX/caretY、只在镜内按字符/行吸附。放大目标行 = [EditorEngine.caret]（选区端点拖拽即活动端 head），逐帧在 draw 读 →
 * 零重组。超长网格行无整行 layout，测量光标附近一段列窗口绘制。
 *
 * 忠实镜像编辑器的光标/选区：空选区（拖光标手柄）画正文 + 随 [caretVisible]（blink）闪烁的光标；有选区（拖端点）画
 * 正文 + [EditorColors.selection] 选区底色、不画光标（端点即选区高亮边缘）——与 [EditorCanvas]/[CursorOverlay] 一致。
 *
 * 边缘为「液态玻璃」（折射 + 色散，无模糊）+ 一圈内阴影（立体感）。Android 13+ 有实现，Android <13 退化描边。
 *
 * **宿主在窗口级 [Popup]**（而非编辑器内 Canvas）：胶囊需上浮到编辑器上方的工具栏/状态栏空间（近顶不被手指遮），但编辑器 Box
 * 有 clipToBounds、且本层带 RenderEffect 会渲到与节点等大的离屏缓冲 → 画不出编辑器边界。故改为:一个零尺寸「锚」以 deferred
 * `offset{}` 逐帧移到胶囊「编辑器局部」左上角（layout 阶段跟随、无重组），[Popup] 锚定它 → 映射到窗口坐标、越出编辑器边界。
 * Popup 内容仅「胶囊 + [MAGNIFIER_POPUP_PAD]」大小、定位在手指上方 → 不抢拖拽触摸；玻璃 shader 只作用这一小块、uniform 恒定只建一次。
 */
@Composable
internal fun MagnifierOverlay(
    engine: EditorEngine,
    colors: EditorColors,
    active: () -> Boolean,
    dragPos: () -> Offset?,
    caretVisible: () -> Boolean,
    viewportWidth: () -> Float,
    contentTopInWindow: () -> Float,
    scrollX: () -> Float,
    scrollY: () -> Float,
    lineTopPx: (Int) -> Float,
    lineHeightPx: Float,
    refBaselinePx: Float,
    layoutFor: (Int) -> TextLayoutResult?,
    textMeasurer: TextMeasurer,
    textStyle: TextStyle,
    numberStyle: TextStyle,
    charW: Float,
    isGridLine: (Int) -> Boolean,
    gridRefBaseline: Float,
    gridRefCursorTop: Float,
    gridRefCursorBottom: Float,
    gutterWidthPx: Float,
    padXPx: Float,
    // 语法高亮状态链（null = 无高亮）：网格长行切片取着色段，与主画布同源。
    highlightCache: HighlightCache? = null,
) {
    // show/hide 快速淡入淡出：alpha 随 active 起落，Popup 内容 graphicsLayer 应用整层透明度。淡入偏快（抓取即现）、淡出稍慢
    // （消失最显突兀，给足过渡）；都仍是「快速」量级，时长可再调。
    val showing = active()
    val alpha = animateFloatAsState(
        targetValue = if (showing) 1f else 0f,
        animationSpec = tween(durationMillis = if (showing) 160 else 260),
        label = "magnifierAlpha",
    )
    // Popup 存在与否：alpha>~0（可见或淡出中）才挂 Popup。用 computedStateOf 只在阈值翻转时重组（非逐帧），
    // 且省去 derivedStateOf 的缓存与快照失效开销；淡出的渐隐由内容 graphicsLayer 的 alpha 完成，alpha≈0 时才撤 Popup。
    val visible by remember { computedStateOf { alpha.value > 0.001f } }
    // 最后一帧的连续参考点 [x,y]（普通 remember、非快照——写不触发重组/重绘）。松手后 dragPos 置空时用它 → 胶囊留在原位淡出，
    // 而非回落到吸附后的最终光标位置再淡出。NaN 表示尚无有效值（回落到光标）。
    val lastRef = remember { floatArrayOf(Float.NaN, Float.NaN) }
    // 支持液态玻璃边（Android 13+ / 桌面）时靠玻璃 rim 界定边缘、不画硬描边；不支持（Android <13）时才退化画描边。
    val glassSupported = remember { isMagnifierGlassSupported() }
    val density = LocalDensity.current
    // 玻璃 RenderEffect：胶囊在 Popup 内容中固定于 (pad,pad,wl,hl) → uniform 恒定、只建一次；作用图层仅「胶囊+2·pad」大小 → shader 有界省算。
    val glassEffect = remember(density, glassSupported) {
        if (!glassSupported) null else with(density) {
            magnifierGlassRenderEffect(
                left = MAGNIFIER_POPUP_PAD.toPx(),
                top = MAGNIFIER_POPUP_PAD.toPx(),
                width = MAGNIFIER_WIDTH.toPx(),
                height = MAGNIFIER_HEIGHT.toPx(),
                cornerRadius = MAGNIFIER_HEIGHT.toPx() / 2f,
                refractionHeight = MAGNIFIER_REFRACTION_HEIGHT.toPx(),
                refractionAmount = MAGNIFIER_REFRACTION_AMOUNT.toPx(),
                depthEffect = MAGNIFIER_DEPTH_EFFECT,
                chromaticAberration = MAGNIFIER_DISPERSION,
            )
        }
    }
    val loupeClipPath = remember(density) {
        with(density) {
            val pad = MAGNIFIER_POPUP_PAD.toPx()
            val wl = MAGNIFIER_WIDTH.toPx()
            val hl = MAGNIFIER_HEIGHT.toPx()
            val radius = hl / 2f
            Path().apply {
                addRoundRect(RoundRect(Rect(pad, pad, pad + wl, pad + hl), CornerRadius(radius, radius)))
            }
        }
    }

    // 当帧胶囊几何（**编辑器局部坐标**）。offset 锚（定位 Popup）与 Popup 内 Canvas（画内容）都调它 → 同帧同值。dragPos 非空时记
    // lastRef（两处调用同帧同值、幂等）。返回 null（当前行无 layout）时不定位/不画。
    fun computeLoupe(d: Density): LoupeGeom? {
        val sX = scrollX()
        val sY = scrollY()
        val pos = engine.caret
        val cLine = pos.line
        val col = pos.column.coerceIn(0, engine.buffer.lineLength(cLine))
        val textX = gutterWidthPx + padXPx - sX
        val caretX: Float
        val caretTopY: Float
        val caretBotY: Float
        if (isGridLine(cLine)) {
            val base = lineTopPx(cLine) - sY + (refBaselinePx - gridRefBaseline)
            caretX = textX + col * charW
            caretTopY = base + gridRefCursorTop
            caretBotY = base + gridRefCursorBottom
        } else {
            val layout = layoutFor(cLine) ?: return null
            val cr = layout.getCursorRect(col)
            val base = lineTopPx(cLine) - sY + (refBaselinePx - layout.firstBaseline)
            caretX = textX + cr.left
            caretTopY = base + cr.top
            caretBotY = base + cr.bottom
        }
        val caretMidY = (caretTopY + caretBotY) / 2f
        // 两轴参考用连续手指位置（拖拽点：x 为原始手指 x、y 为含 grabDy 的光标中心 y），松手无拖拽点时用 lastRef 定格、再无回落光标。
        val dp = dragPos()
        val refX: Float
        val refY: Float
        if (dp != null) {
            refX = dp.x
            refY = dp.y
            lastRef[0] = refX
            lastRef[1] = refY
        } else {
            refX = if (lastRef[0].isNaN()) caretX else lastRef[0]
            refY = if (lastRef[1].isNaN()) caretMidY else lastRef[1]
        }
        val wl = with(d) { MAGNIFIER_WIDTH.toPx() }
        val hl = with(d) { MAGNIFIER_HEIGHT.toPx() }
        val gap = with(d) { MAGNIFIER_GAP.toPx() }
        val margin = with(d) { MAGNIFIER_MARGIN.toPx() }
        val radius = hl / 2f
        val halfW = wl / 2f
        // 胶囊中心 x 跟随手指、贴左右边缘钳住（按视口宽）；垂直始终浮在光标上方 gap（refY≈光标中心，减半行 → 连续「光标顶」）。
        val cx = refX.coerceIn(margin + halfW, (viewportWidth() - margin - halfW).coerceAtLeast(margin + halfW))
        // 顶部下限允许上浮到窗口顶附近（越过工具栏/状态栏）：胶囊顶在窗口 y ≥ margin ⇒ 编辑器局部 top ≥ margin − 内容顶在窗口 y。
        val minTop = margin - contentTopInWindow()
        val top = (refY - lineHeightPx / 2f - gap - hl).coerceAtLeast(minTop)
        val cyc = top + hl / 2f
        return LoupeGeom(cLine, col, caretX, caretTopY, caretBotY, refX, refY, cx, cyc, Rect(cx - halfW, top, cx + halfW, top + hl), radius)
    }

    // 零尺寸锚：deferred offset 到胶囊「编辑器局部」左上角（layout 阶段逐帧跟随、无重组；闲时 alpha≈0 直接归零、不读 caret/scroll）。
    // Popup 锚定它 → 映射到窗口坐标、越出编辑器 clipToBounds 的边界，可浮到工具栏/状态栏上。
    Box(
        Modifier.offset {
            if (alpha.value <= 0.001f) IntOffset.Zero
            else computeLoupe(this)?.let { IntOffset(it.rect.left.roundToInt(), it.rect.top.roundToInt()) } ?: IntOffset.Zero
        }
    ) {
        if (visible) {
            val padPx = with(density) { MAGNIFIER_POPUP_PAD.roundToPx() }
            Popup(
                alignment = Alignment.TopStart,
                offset = IntOffset(-padPx, -padPx), // 胶囊在 Popup 内容里位于 (pad,pad)，故内容左上 = 锚(胶囊左上) − pad
                properties = PopupProperties(focusable = false, clippingEnabled = false),
            ) {
                // 内容分三层，整组套【一个】alpha 层统一淡入淡出（放在最外 wrapping Box、缓冲含四周 pad → 悬浮投影软边不被离屏缓冲
                // 边界硬裁；也避免每层各自半透叠加的脏合成）：① 底层悬浮投影（真·dropShadow、在玻璃之下）；② 玻璃 Canvas（放大内容+折射/色散）；
                // ③ 顶层玻璃质感 overlay（内阴影收边 + 凸面薄顶光/底阴 + 顶缘光，均在玻璃之上、不被折射）——三层叠出"浮在屏上的水珠"立体感。
                Box(
                    Modifier
                        .size(MAGNIFIER_WIDTH + MAGNIFIER_POPUP_PAD * 2, MAGNIFIER_HEIGHT + MAGNIFIER_POPUP_PAD * 2)
                        .graphicsLayer { this.alpha = alpha.value },
                ) {
                    // ① 悬浮投影：胶囊形 dropShadow，画在玻璃层之下（首个子节点）。
                    Box(
                        Modifier
                            .offset(MAGNIFIER_POPUP_PAD, MAGNIFIER_POPUP_PAD)
                            .size(MAGNIFIER_WIDTH, MAGNIFIER_HEIGHT)
                            .dropShadow(
                                shape = MAGNIFIER_SHAPE,
                                shadow = Shadow(
                                    radius = MAGNIFIER_DROP_RADIUS,
                                    spread = 0.dp,
                                    color = Color.Black.copy(alpha = MAGNIFIER_DROP_ALPHA),
                                    offset = DpOffset(0.dp, MAGNIFIER_DROP_DY),
                                ),
                            ),
                    )
                    Canvas(
                        Modifier
                            .size(MAGNIFIER_WIDTH + MAGNIFIER_POPUP_PAD * 2, MAGNIFIER_HEIGHT + MAGNIFIER_POPUP_PAD * 2)
                            .graphicsLayer {
                                renderEffect = glassEffect // 恒定：胶囊在图层内固定位置，uniform 不变、只建一次；alpha 由最外 wrapping 层统一施加
                            }
                    ) {
                        val g = computeLoupe(this) ?: return@Canvas
                        val m = MAGNIFIER_SCALE
                        val pad = MAGNIFIER_POPUP_PAD.toPx()
                        val wl = MAGNIFIER_WIDTH.toPx()
                        val hl = MAGNIFIER_HEIGHT.toPx()
                        val radius = g.radius
                        val sY = scrollY()
                        val textX = gutterWidthPx + padXPx - scrollX()
                        val sel = engine.selection // 有选区（拖端点）→ 画选区底色、不画光标；空选区（拖光标）→ 画随 blink 的光标
                        val loupeRect = Rect(pad, pad, pad + wl, pad + hl) // Popup 内容局部坐标（胶囊固定于此、玻璃 uniform 与之对齐）

                        // 悬浮投影不在此画：已移到玻璃层【之下】的真·dropShadow（见 Popup 内容第 ① 层），更大更柔、浮得更高。
                        clipPath(loupeClipPath) {
                            drawRect(colors.background, topLeft = loupeRect.topLeft, size = loupeRect.size)
                            // 放大变换：编辑器局部内容点 (ex,ey) → Popup 内胶囊中心 (pad+wl/2, pad+hl/2)，绕连续参考点 (refX,refY) 放大 m。
                            withTransform({
                                translate((pad + wl / 2f) - m * g.refX, (pad + hl / 2f) - m * g.refY)
                                scale(m, m, Offset.Zero)
                            }) {
                                val lineCount = engine.buffer.lineCount
                                val first = (g.cLine - 2).coerceAtLeast(0)
                                val last = (g.cLine + 2).coerceAtMost(lineCount - 1)
                                var ln = first
                                while (ln <= last) {
                                    val lineTop = lineTopPx(ln) - sY
                                    // 选区底色（在正文下）：与 EditorCanvas 同式——本行落在 [sel.start.line, sel.end.line] 内即画首/末列间的高亮，
                                    // 非末行再补一小段行尾换行位。网格行走等宽矩形、其余走 layout 的 range path。
                                    val inSel = !sel.isEmpty && ln >= sel.start.line && ln <= sel.end.line
                                    if (isGridLine(ln)) {
                                        val textTop = lineTop + (refBaselinePx - gridRefBaseline)
                                        val len = engine.buffer.lineLength(ln)
                                        if (inSel) {
                                            val cS = if (ln == sel.start.line) sel.start.column else 0
                                            val cE = if (ln == sel.end.line) sel.end.column else len
                                            if (cE > cS) drawRect(
                                                colors.selection,
                                                topLeft = Offset(textX + cS * charW, lineTop),
                                                size = Size((cE - cS) * charW, lineHeightPx)
                                            )
                                            if (ln != sel.end.line) drawRect(
                                                colors.selection,
                                                topLeft = Offset(textX + len * charW, lineTop),
                                                size = Size(lineHeightPx * 0.4f, lineHeightPx)
                                            )
                                        }
                                        val c0 = (g.col - 24).coerceIn(0, len)
                                        val c1 = (g.col + 24).coerceIn(0, len)
                                        if (c1 > c0) {
                                            // 与主画布同源：切片带语法着色（放大镜逐帧重测，单行 ≤ 上限的重扫是微秒级）。
                                            val sl =
                                                measureGridSlice(engine, textMeasurer, textStyle, colors.syntax, highlightCache, ln, c0, c1)
                                            drawText(sl, topLeft = Offset(textX + c0 * charW, textTop))
                                        }
                                    } else {
                                        val layout = layoutFor(ln)
                                        if (layout != null) {
                                            val textTop = lineTop + (refBaselinePx - layout.firstBaseline)
                                            if (inSel) {
                                                val len = engine.buffer.lineLength(ln)
                                                val cS = if (ln == sel.start.line) sel.start.column else 0
                                                val cE = if (ln == sel.end.line) sel.end.column else len
                                                if (cE > cS) {
                                                    val path = layout.getPathForRange(cS, cE)
                                                    path.translate(Offset(textX, lineTop)) // 选区底色锚固定行栅格（同主画布），不随基线平移
                                                    drawPath(path, colors.selection)
                                                }
                                                if (ln != sel.end.line) {
                                                    val cr = layout.getCursorRect(len)
                                                    drawRect(
                                                        colors.selection,
                                                        topLeft = Offset(textX + cr.left, lineTop),
                                                        size = Size(lineHeightPx * 0.4f, lineHeightPx)
                                                    )
                                                }
                                            }
                                            // 不传 color：镜内正文沿用 layout 自带的语法高亮色，与主画布一致。
                                            drawText(layout, topLeft = Offset(textX, textTop))
                                        }
                                    }
                                    ln++
                                }
                                // 行号 gutter（编辑器局部坐标 = 主画布屏幕坐标，随内容一同放大）：正文之后铺不透明底色条 [0, gutterWidth]、
                                // 行号右对齐、基线对齐正文基线——与主画布同式。画在正文之后 ⇒ 横滚时盖住滚进 gutter 区的正文。放大镜是绕光标
                                // 的窗口，仅光标靠行首时 gutter 落入镜窗、自然可见（滚到行中时 gutter 在窗外、不画，符合「放大邻域」语义）。
                                run {
                                    val gTop = lineTopPx(first) - sY
                                    val gBot = lineTopPx(last) - sY + lineHeightPx
                                    drawRect(colors.gutterBackground, topLeft = Offset(0f, gTop), size = Size(gutterWidthPx, gBot - gTop))
                                    var gln = first
                                    while (gln <= last) {
                                        val lt = lineTopPx(gln) - sY
                                        val num = textMeasurer.measure((gln + 1).toString(), numberStyle)
                                        val numTop = lt + (refBaselinePx - num.firstBaseline)
                                        drawText(
                                            num,
                                            color = colors.gutterForeground,
                                            topLeft = Offset(gutterWidthPx - padXPx - num.size.width, numTop)
                                        )
                                        gln++
                                    }
                                }
                                // 光标线：仅空选区（拖光标手柄）时画，且随 blink（caretVisible）闪烁；有选区（拖端点）时不画、端点由选区边缘体现。
                                if (sel.isEmpty && caretVisible()) {
                                    drawLine(
                                        colors.cursor,
                                        Offset(g.caretX, g.caretTopY),
                                        Offset(g.caretX, g.caretBotY),
                                        strokeWidth = 1.6f
                                    )
                                }
                            }
                            // 内阴影不在此画：已移到玻璃层【之上】的 innerShadow overlay（不被折射、不与玻璃折射 rim 打架）——见下方 Popup 内容第二层。
                        }
                        // 边框：仅无液态玻璃边的平台画（玻璃 rim 已界定边缘；有玻璃时再画硬描边会与折射 rim 打架）。
                        if (!glassSupported) {
                            drawRoundRect(
                                color = colors.gutterForeground.copy(alpha = 0.35f),
                                topLeft = loupeRect.topLeft,
                                size = loupeRect.size,
                                cornerRadius = CornerRadius(radius, radius),
                                style = Stroke(width = MAGNIFIER_BORDER.toPx()),
                            )
                        }
                    }
                    // ③ 玻璃质感 overlay：只留一层 innerShadow 收边。玻璃的"鼓起"改由折射 shader 的 depthEffect 提供（见 magnifierGlassRenderEffect）——
                    // overlay 不再画渐变/rim（那些盖在正文上的手绘光看着不自然，已撤）。
                    Box(
                        Modifier
                            .offset(MAGNIFIER_POPUP_PAD, MAGNIFIER_POPUP_PAD)
                            .size(MAGNIFIER_WIDTH, MAGNIFIER_HEIGHT)
                            .innerShadow(
                                shape = MAGNIFIER_SHAPE,
                                shadow = Shadow(
                                    radius = 14.dp,
                                    spread = 0.dp,
                                    color = Color.Black.copy(alpha = 0.25f),
                                    offset = DpOffset(0.dp, 1.dp)
                                ),
                            ),
                    )
                }
            }
        }
    }
}
