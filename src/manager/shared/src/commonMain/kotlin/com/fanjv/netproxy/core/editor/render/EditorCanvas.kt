// 改编自 YuKongA/Scripta（Apache-2.0），由 NETPROXY 修改。
package com.fanjv.netproxy.core.editor.render

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.unit.dp
import com.fanjv.netproxy.core.editor.EditorColors
import com.fanjv.netproxy.core.editor.EditorEngine
import com.fanjv.netproxy.core.editor.LineNumberMode
import com.fanjv.netproxy.core.editor.LruCache
import com.fanjv.netproxy.core.editor.find.FindSpan
import com.fanjv.netproxy.core.editor.highlight.HighlightCache
import com.fanjv.netproxy.core.editor.highlight.SyntaxColors
import com.fanjv.netproxy.core.editor.highlight.clipSpansToWindow
import com.fanjv.netproxy.core.editor.highlight.highlightedText
import com.fanjv.netproxy.core.editor.text.BracketPair
import com.fanjv.netproxy.core.editor.text.TextPosition
import com.fanjv.netproxy.core.editor.text.TextRange
import kotlin.math.PI
import kotlin.math.TAU
import kotlin.math.acos
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.sin

/** 网格行可见列切片缓存的键：行 + 量化后的列窗口 [start,end) + 文档版本（编辑即失效）。 */
private data class GridSliceKey(val line: Int, val start: Int, val end: Int, val version: Int)

/**
 * 网格切片测量（主画布与放大镜共用）：可见列窗口切片 + 裁剪到窗口的着色段。colorOnly——网格等宽
 * 算术假设基础字宽，字重会改度量、颜色不会。超过分词上限的行 spans 为空，自然退回纯色。
 */
internal fun measureGridSlice(
    engine: EditorEngine,
    textMeasurer: TextMeasurer,
    textStyle: TextStyle,
    syntax: SyntaxColors,
    highlightCache: HighlightCache?,
    line: Int,
    from: Int,
    until: Int,
): TextLayoutResult {
    val slice = engine.buffer.textInRange(TextRange(TextPosition(line, from), TextPosition(line, until)))
    val spans = highlightCache?.spansForLine(line) { engine.buffer.lineText(it) } ?: emptyList()
    val clipped = clipSpansToWindow(spans, from, until)
    return if (clipped.isEmpty()) textMeasurer.measure(slice, textStyle, softWrap = false)
    else textMeasurer.measure(highlightedText(slice, clipped, syntax, colorOnly = true), textStyle, softWrap = false)
}

/** 网格行切片列窗口量化粒度：窗口左右对齐到 32 列倍数，横滚每 32 列才换一次 key、其余帧命中缓存。 */
private const val GRID_SLICE_QUANTUM = 32

/**
 * 泪滴手柄路径：尖端 ([tipX],[tipY]) 贴光标底，body 圆（半径 [r]）沿单位向量 ([ux],[uy]) 从尖端向外下方悬挂，
 * 尖端到圆心距 [l]（须 > r，越大越尖）。两侧为「尖端到圆的切线」、外缘为圆的大弧，合成有尖角的水滴形。
 * 光标手柄尖朝正上、选区起点尖朝右上（body 左下）、终点尖朝左上（body 右下），起点/终点为镜像对。
 */
private fun buildTeardropPath(tipX: Float, tipY: Float, ux: Float, uy: Float, r: Float, l: Float): Path {
    val cx = tipX + l * ux
    val cy = tipY + l * uy
    val gamma = acos((r / l).toDouble().coerceIn(-1.0, 1.0)) // 圆心处的半张角（切线与圆心-尖端连线夹角）
    val phi = atan2((tipY - cy).toDouble(), (tipX - cx).toDouble()) // 圆心 → 尖端 方向（rad）
    val t1 = phi + gamma // 一侧切点的圆心角
    val t1x = (cx + r * cos(t1)).toFloat()
    val t1y = (cy + r * sin(t1)).toFloat()
    val rad2deg = 180.0 / PI
    val bounds = Rect(cx - r, cy - r, cx + r, cy + r)
    return Path().apply {
        moveTo(tipX, tipY)
        lineTo(t1x, t1y)
        // 从 t1 切点起，扫过「背向尖端」的大弧 (2π − 2γ) 到另一切点，close 收回尖端 → 实心水滴。
        arcTo(bounds, (t1 * rad2deg).toFloat(), ((TAU - 2 * gamma) * rad2deg).toFloat(), forceMoveTo = false)
        close()
    }
}

/**
 * 只绘制可见行的画布。从 [firstVisibleLine] 向下按 [lineTopPx] 走，直到超出视口。行高取自各行 layout
 * （换行模式下一行可占多视觉行），因此对换行/不换行统一处理。
 *
 * 行号横向锚定见 [lineNumberMode]：正文/光标/手柄画完后统一铺不透明 gutter 条 + 行号，滚进来的正文透不进
 * 行号区。[LineNumberMode.PinnedToScreen] 的 gutter/行号钉屏幕左侧；[LineNumberMode.PinnedToLine] 的 gutter/
 * 行号随内容横移、滚到右侧一并从左边滑出。
 *
 * 每行文字/光标/选区/预编辑都按 `refBaselinePx - layout.firstBaseline` 做基线平移，使所有行（中/英/混排）
 * 的基线落在同一水平线，抵消 CJK/拉丁字体度量差导致的整行基线偏移。
 *
 * 超长「网格行」（[isGridLine] 为真）不整行 shaping：只测量/绘制落在视口内的可见列窗口切片，几何（光标/
 * 选区/手柄）用等宽算术（[charW] + 参考字符垂直度量 [gridRefBaseline]/[gridRefCursorTop]/[gridRefCursorBottom]）。
 *
 * 双指缩放预览（[previewScale] != 1f）：draw 阶段用运行态仿射 (s=[previewScale], tx=[previewTx], ty=[previewTy]) 变换正文——
 * screenX = s·px + tx、screenY = s·py + ty。手势由上层「绕当前双指中点缩放 + 中点位移平移」逐帧增量累积 → **四向自由跟手**；
 * **gutter/行号**横向钉左（tx 恒 0、只随字号缩放、不横移），纵向与正文一致（同 ty）。字号未变、layout 未重排，Skia 按缩放后度量
 * 重栅格化 → 文字清晰、零重排；缩小 / 平移使可见带外扩时 [firstVisibleLine] 传入外扩量补齐露出的行。变换可越界（进空白），
 * rubber-band / 松手 settle 由上层处理，本层不钳制。松手 commitZoom 把 (s,tx,ty) 折进真实 scroll（自相似 + TextMotion ⇒ 逐像素接续）。
 */
@Composable
internal fun EditorCanvas(
    engine: EditorEngine,
    cacheLines: Int,
    colors: EditorColors,
    textMeasurer: TextMeasurer,
    textStyle: TextStyle,
    numberStyle: TextStyle,
    lineHeightPx: Float,
    gutterWidthPx: Float,
    padXPx: Float,
    lineNumberMode: LineNumberMode,
    scrollX: () -> Float,
    scrollY: () -> Float,
    firstVisibleLine: (Float) -> Int,
    lineTopPx: (Int) -> Float,
    refBaselinePx: Float,
    caretHandleVisible: () -> Boolean,
    modifier: Modifier = Modifier,
    selectionHandlesVisible: () -> Boolean = { true },
    handleRadiusPx: Float,
    layoutFor: (Int) -> TextLayoutResult?,
    charW: Float,
    isGridLine: (Int) -> Boolean,
    gridRefBaseline: Float,
    gridRefCursorBottom: Float,
    findSpansForLine: (Int) -> List<FindSpan> = { emptyList() },
    activeFindIndex: () -> Int = { -1 },
    // 匹配括号（光标邻接括号时的两个单字符位置）：draw 读 derivedState——光标动只重绘、不重组。
    bracketMatch: () -> BracketPair? = { null },
    // 语法高亮状态链（null = 无高亮）：网格长行的可见列切片据此取着色段。draw 恒在同帧组合之后，
    // 组合里的 ensureHighlightFresh 已截断状态链，这里直接取即可。
    highlightCache: HighlightCache? = null,
    previewScale: () -> Float = { 1f },
    previewTx: () -> Float = { 0f },
    previewTy: () -> Float = { 0f },
) {
    // 行号 layout 缓存：行号只依赖行下标与 numberStyle，draw 里逐帧重测会击穿 TextMeasurer 仅 8 条的
    // 内部缓存（可见行常几十行、必然大量 miss）。numberStyle 变化（字号/配色）时整表失效；有界 LRU
    // 超上限淘汰最久未用，避免整表 clear() 把可见行号一并丢弃。缓存与逐帧重测输出一致，仅省掉重复布局。
    val numberLayoutCache = remember(numberStyle, cacheLines) { LruCache<Int, TextLayoutResult>(cacheLines) }
    // 网格行可见列切片缓存：横滚/纵向 fling 时避免每帧 textInRange 新建切片 String + measure 重 shaping。
    // key 含文档版本（编辑即失效），列窗口量化到 32 列 → 窗口内滚动/闪烁/拖选帧全命中，横滚每 32 列才重测一次。
    // 整表失效 key：textStyle（字号/前景）之外还要 colors.syntax 与 highlightCache——切片现在带语法着色，
    // 仅语法色变化时 textStyle 内容相同（remember 按 equals 比），换插件时 version 也不动，都得单列。
    val gridSliceCache = remember(textStyle, colors.syntax, highlightCache) { LruCache<GridSliceKey, TextLayoutResult>(256) }
    // 泪滴手柄路径按 kind 预建缓存（尖端在原点、body 沿方向悬挂）：只依赖 handleRadiusPx（固定 dp），绘制时每帧只 translate
    // 到光标底 + drawPath，免去逐帧新建 Path + acos/atan2 + arcTo 弧线细分（drawHandle 每帧对每个可见手柄都画一次）。
    val diag = 0.70710677f
    val caretTeardrop = remember(handleRadiusPx) { buildTeardropPath(0f, 0f, 0f, 1f, handleRadiusPx, handleRadiusPx * 1.4f) }
    val startTeardrop = remember(handleRadiusPx) { buildTeardropPath(0f, 0f, -diag, diag, handleRadiusPx, handleRadiusPx * 1.4f) }
    val endTeardrop = remember(handleRadiusPx) { buildTeardropPath(0f, 0f, diag, diag, handleRadiusPx, handleRadiusPx * 1.4f) }
    val deferredNumbers = remember { DeferredLineNumbers() }
    Canvas(modifier) {
        // 在 draw 阶段读取滚动量：滚动只触发本画布重绘，不再让上层每滚 1px 重组。
        val sX = scrollX()
        val sY = scrollY()
        // 缩放预览的运行态仿射在 draw 阶段读：previewScale/previewTx/previewTy 每事件变、仅重绘（零重组/零重排）。(1,0,0) 时退化为原状。
        // screenX = s·px + hTranslateText、screenY = s·py + vTranslate（px/py 为相对 sX/sY 的内容坐标）。四向自由跟手由上层逐帧累积
        // （可越界，rubber-band / 松手 settle 在上层做）→ 本层不钳制、直接用。
        val s = previewScale()
        val hTranslateText = previewTx()
        val vTranslate = previewTy()
        val preTop = -vTranslate / s // 可见带上界（预缩放屏幕 y）：由 screenY=0 反解 py = −vTranslate/s，作循环起点/可见判定基准
        val preBottom = (size.height - vTranslate) / s // 可见带下界：由 screenY=size.height 反解，作循环终止边界（over-draw）
        // 当前行整行高亮的预缩放矩形：经横向变换 screenX=s·px+hTranslateText 后仍铺满视口宽 [0, size.width]——否则缩小(s<1)时
        // 直接用 size.width 会被 s 缩窄、右侧铺不满（「高亮不到底」）。s==1 时 hlLeft=0、hlWidth=size.width，与原状一致。
        val hlLeft = -hTranslateText / s
        val hlWidth = size.width / s
        val bufVersion = engine.buffer.version // 网格切片缓存键用；编辑变更即让旧切片失效
        val pinnedToScreen = lineNumberMode == LineNumberMode.PinnedToScreen
        // gutter 与行号的横向偏移：固定于屏幕钉在左侧（0）；固定于行随内容横移（sX），gutter 底色条连同行号
        // 一起向左滑出。两种模式都有区别于正文区的 gutter 底色（[colors.gutterBackground]）。
        val gutterScroll = if (pinnedToScreen) 0f else sX

        // 背景铺满整视口，**不参与缩放**——否则缩小预览时缩过的背景盖不满视口、露出上一帧/黑边。
        drawRect(colors.background, topLeft = Offset.Zero, size = size)

        // 逐行收集的行号（行, 预缩放屏幕顶 y）：复用原始数组缓冲，滚动/闪烁帧零装箱零分配。
        deferredNumbers.clear()
        val matchedBrackets = bracketMatch()

        // 正文/选区/预编辑/手柄：横向绕焦点（hTranslateText）+ 纵向绕焦点（vTranslate）→ screenX=s·px+hTranslateText、
        // screenY=s·py+vTranslate。放大时焦点左侧正文左移滑到 gutter 后、上方内容上移、焦点处停在指下。scale==1 且两平移=0 时恒等。
        withTransform({ translate(hTranslateText, vTranslate); scale(s, s, Offset.Zero) }) {
            val sel = engine.selection
            val comp = engine.composing
            val textX = gutterWidthPx + padXPx - sX
            val lineCount = engine.buffer.lineCount

            fun drawLineNumber(line: Int, top: Float) {
                deferredNumbers.add(line, top)
            }

            var line = firstVisibleLine(preTop).coerceIn(0, (lineCount - 1).coerceAtLeast(0))
            while (line < lineCount) {
                val top = lineTopPx(line) - sY
                if (top >= preBottom) break

                if (isGridLine(line)) {
                    // 超长网格行：只测量/绘制可见列窗口，几何用等宽算术（单视觉行，行高 = lineHeightPx）。
                    val h = lineHeightPx
                    if (top + h > preTop) {
                        val lineLen = engine.buffer.lineLength(line)
                        val textTop = top + (refBaselinePx - gridRefBaseline)
                        if (sel.isEmpty && sel.start.line == line) {
                            drawRect(colors.currentLine, topLeft = Offset(hlLeft, top), size = Size(hlWidth, h))
                        }
                        // 查找命中底色（选区之下）：网格行走等宽算术。当前命中用强调色。
                        val findSpans = findSpansForLine(line)
                        if (findSpans.isNotEmpty()) {
                            val act = activeFindIndex()
                            for (sp in findSpans) {
                                val fS = sp.startCol.coerceIn(0, lineLen)
                                val fE = sp.endCol.coerceIn(0, lineLen)
                                if (fE > fS) drawRect(
                                    if (sp.matchIndex == act) colors.findMatchActive else colors.findMatch,
                                    topLeft = Offset(textX + fS * charW, top),
                                    size = Size((fE - fS) * charW, h)
                                )
                            }
                        }
                        // 匹配括号底色：网格行同走等宽算术（单字符格）。
                        matchedBrackets?.let { bm ->
                            if (bm.open.line == line && bm.open.column < lineLen) {
                                drawRect(colors.bracketMatch, topLeft = Offset(textX + bm.open.column * charW, top), size = Size(charW, h))
                            }
                            if (bm.close.line == line && bm.close.column < lineLen) {
                                drawRect(colors.bracketMatch, topLeft = Offset(textX + bm.close.column * charW, top), size = Size(charW, h))
                            }
                        }
                        if (!sel.isEmpty && line >= sel.start.line && line <= sel.end.line) {
                            val cS = if (line == sel.start.line) sel.start.column else 0
                            val cE = if (line == sel.end.line) sel.end.column else lineLen
                            if (cE > cS) {
                                drawRect(colors.selection, topLeft = Offset(textX + cS * charW, top), size = Size((cE - cS) * charW, h))
                            }
                            if (line != sel.end.line) {
                                drawRect(
                                    colors.selection,
                                    topLeft = Offset(textX + lineLen * charW, top),
                                    size = Size(lineHeightPx * 0.4f, h)
                                )
                            }
                        }
                        // 正文：只切落在视口内的列窗口测量，避免 shaping 整行。列窗口量化到 32 列倍数（左取整、右上取整
                        // 钳到行长），使小幅横滚落在同一量化窗口 → 命中 gridSliceCache，仅每跨 32 列才重测；多切的 ≤64
                        // 个字符落在视口外、由 clipToBounds 裁掉，视觉无差。
                        // 可见列窗口按预览缩放补偿：缩小(s<1)时屏上可见内容宽 = size.width/s（更宽），左缘内容 x 随焦点缩放偏移
                        // hTranslateText/s；否则切片覆盖不到缩小后新露出的右侧列 → 长行右段缺失。s==1 退化为原状（仅切文本区）。
                        val cols = if (s == 1f) {
                            EditorGeometry.gridVisibleColumns(
                                sX,
                                (size.width - gutterWidthPx - padXPx * 2).coerceAtLeast(1f),
                                charW,
                                lineLen
                            )
                        } else {
                            EditorGeometry.gridVisibleColumns(sX - hTranslateText / s, size.width / s, charW, lineLen)
                        }
                        if (cols.last > cols.first) {
                            val q = GRID_SLICE_QUANTUM
                            val qStart = (cols.first / q) * q
                            val qEnd = (((cols.last + q - 1) / q) * q).coerceAtMost(lineLen)
                            val sliceLayout = gridSliceCache.getOrPut(GridSliceKey(line, qStart, qEnd, bufVersion)) {
                                measureGridSlice(engine, textMeasurer, textStyle, colors.syntax, highlightCache, line, qStart, qEnd)
                            }
                            // 不传 color：切片自带语法 span 色，未覆盖处用 textStyle 的前景色（同普通行画法）。
                            drawText(sliceLayout, topLeft = Offset(textX + qStart * charW, textTop))
                        }
                        drawLineNumber(line, top)
                    }
                    line++
                    continue
                }

                val layout = layoutFor(line)
                if (layout == null) {
                    line++; continue
                }
                val h = layout.size.height.toFloat()
                val textTop = top + (refBaselinePx - layout.firstBaseline) // 基线对齐后的绘制顶
                if (top + h > preTop) {
                    // 当前行淡色高亮（无选择时）：铺满整行宽（含 gutter 区）。固定模式下左段会被文末 gutter 条盖住、
                    // 视觉不变；跟随模式下 gutter 条随内容滚走，整行仍均匀高亮、左侧不留缺口。
                    if (sel.isEmpty && sel.start.line == line) {
                        drawRect(colors.currentLine, topLeft = Offset(hlLeft, top), size = Size(hlWidth, h))
                    }
                    // 查找命中底色（选区之下）：range path 与选区同式、锚固定行栅格 top。当前命中用强调色。
                    val findSpans = findSpansForLine(line)
                    if (findSpans.isNotEmpty()) {
                        val act = activeFindIndex()
                        val lineLen = engine.buffer.lineLength(line)
                        for (sp in findSpans) {
                            val fS = sp.startCol.coerceIn(0, lineLen)
                            val fE = sp.endCol.coerceIn(0, lineLen)
                            if (fE > fS) {
                                val p = layout.getPathForRange(fS, fE)
                                p.translate(Offset(textX, top))
                                drawPath(p, if (sp.matchIndex == act) colors.findMatchActive else colors.findMatch)
                            }
                        }
                    }
                    // 匹配括号底色：单字符 range path，与查找同式（softWrap 折行几何由 layout 兜住）。
                    matchedBrackets?.let { bm ->
                        val lineLen = engine.buffer.lineLength(line)
                        fun drawBracketAt(col: Int) {
                            if (col < lineLen) {
                                val p = layout.getPathForRange(col, col + 1)
                                p.translate(Offset(textX, top))
                                drawPath(p, colors.bracketMatch)
                            }
                        }
                        if (bm.open.line == line) drawBracketAt(bm.open.column)
                        if (bm.close.line == line) drawBracketAt(bm.close.column)
                    }
                    // 选区底色纵向锚到固定行栅格 top（非 textTop）：须行行相接铺满不重叠——跟随 textTop（各行基线平移不一）会交叠。
                    if (!sel.isEmpty && line >= sel.start.line && line <= sel.end.line) {
                        val lineLen = engine.buffer.lineLength(line)
                        val cS = if (line == sel.start.line) sel.start.column else 0
                        val cE = if (line == sel.end.line) sel.end.column else lineLen
                        if (cE > cS) {
                            val path = layout.getPathForRange(cS, cE)
                            path.translate(Offset(textX, top)) // getPathForRange 的行盒为 [0,lineHeight] → 平移到 [top, top+行高]
                            drawPath(path, colors.selection)
                        }
                        if (line != sel.end.line) {
                            val cr = layout.getCursorRect(lineLen)
                            drawRect(
                                colors.selection,
                                topLeft = Offset(textX + cr.left, top),
                                size = Size(lineHeightPx * 0.4f, lineHeightPx)
                            )
                        }
                    }
                    // 正文（含换行后的多视觉行）。不传 color：layout 自带基础色 + 语法高亮 span 色。
                    drawText(layout, topLeft = Offset(textX, textTop))
                    // 行号（基线对齐到正文基线）；命中缓存则跳过重测（LRU 自动淘汰，无需手动清空）
                    drawLineNumber(line, top)
                }
                line++
            }

            // 预编辑下划线
            comp?.let { c ->
                val cLine = c.start.line
                if (isGridLine(cLine)) {
                    val textTop = lineTopPx(cLine) - sY + (refBaselinePx - gridRefBaseline)
                    val len = engine.buffer.lineLength(cLine)
                    val xS = textX + c.start.column.coerceIn(0, len) * charW
                    val xE = textX + c.end.column.coerceIn(0, len) * charW
                    val y = textTop + gridRefCursorBottom - 2f
                    drawLine(colors.cursor, Offset(xS, y), Offset(xE, y), strokeWidth = 3f)
                } else {
                    val layout = layoutFor(cLine)
                    if (layout != null) {
                        val textTop = lineTopPx(cLine) - sY + (refBaselinePx - layout.firstBaseline)
                        val len = engine.buffer.lineLength(cLine)
                        val startRect = layout.getCursorRect(c.start.column.coerceIn(0, len))
                        val endRect = layout.getCursorRect(c.end.column.coerceIn(0, len))
                        if (startRect.top == endRect.top) { // 同一视觉行
                            val y = textTop + startRect.bottom - 2f
                            drawLine(colors.cursor, Offset(textX + startRect.left, y), Offset(textX + endRect.left, y), strokeWidth = 3f)
                        }
                    }
                }
            }

            // 光标不在此画：拆到独立的 [CursorOverlay] 图层，闪烁只切该层 alpha、不重放整块正文画布（见 P10）。

            // 拖动手柄（泪滴）：尖端贴光标底、body 圆朝外下方悬挂作抓取区。选区两端按 selectionHandlesVisible 控制、
            // 光标手柄按 caretHandleVisible 控制（鼠标交互时二者均隐藏——桌面/鼠标不需要触摸取词手柄）。
            // 网格行用等宽算术定光标矩形，其余走该行 layout。缩放预览期（s != 1f）隐藏——避免手柄随内容缩放显得突兀，
            // 松手提交后按新布局重新出现，位置正确。命中盒仍由 EditorGeometry.handleGeometry（上层命中侧）给出、覆盖此泪滴。
            fun drawHandle(kind: HandleKind, pos: TextPosition) {
                val caretLeft: Float
                val crBottomY: Float
                if (isGridLine(pos.line)) {
                    val col = pos.column.coerceIn(0, engine.buffer.lineLength(pos.line))
                    val base = lineTopPx(pos.line) - sY + (refBaselinePx - gridRefBaseline)
                    caretLeft = textX + col * charW
                    crBottomY = base + gridRefCursorBottom
                } else {
                    val layout = layoutFor(pos.line) ?: return
                    val cr = layout.getCursorRect(pos.column.coerceIn(0, engine.buffer.lineLength(pos.line)))
                    val base = lineTopPx(pos.line) - sY + (refBaselinePx - layout.firstBaseline)
                    caretLeft = textX + cr.left
                    crBottomY = base + cr.bottom
                }
                // 按 kind 取预建泪滴（尖端在原点、body 朝外下方悬挂：光标↓、起点↙、终点↘），translate 到光标底后 drawPath。
                val path = when (kind) {
                    HandleKind.Caret -> caretTeardrop
                    HandleKind.SelectionStart -> startTeardrop
                    HandleKind.SelectionEnd -> endTeardrop
                }
                translate(caretLeft, crBottomY) { drawPath(path, colors.handle) }
            }
            if (s == 1f) {
                if (!sel.isEmpty) {
                    if (selectionHandlesVisible()) {
                        drawHandle(HandleKind.SelectionStart, sel.start)
                        drawHandle(HandleKind.SelectionEnd, sel.end)
                    }
                } else if (caretHandleVisible()) {
                    drawHandle(HandleKind.Caret, sel.start)
                }
            }
        }

        // gutter 不透明条 + 行号的横向变换分两种模式：
        //  - 固定于屏幕（PinnedToScreen）：钉左，hTranslate=0，不随缩放焦点横移；正文/光标/手柄画完后铺、盖住横滚进来的正文。
        //  - 固定于行（PinnedToLine）：gutter 属该行坐标系，须与正文用**同一**横向平移 hTranslateText——否则四向缩放横移时
        //    正文按 screenX=s·px+hTranslateText 走、gutter 却按 s·px+0，行号/底色条与所属正文行横向脱节（错位 hTranslateText）。
        //    静止与换行下 hTranslateText=0，退化为原「钉 0」，故此错位只在新的四向缩放横移时可见。
        // 纵向两模式一致（vTranslate）→ 数字与各行对齐、任意横滚下清晰。缩放预览下条高覆盖整条可见带 [preTop, preBottom]。
        val gutterHTranslate = if (pinnedToScreen) 0f else hTranslateText
        withTransform({ translate(gutterHTranslate, vTranslate); scale(s, s, Offset.Zero) }) {
            drawRect(colors.gutterBackground, topLeft = Offset(-gutterScroll, preTop), size = Size(gutterWidthPx, preBottom - preTop))
            for (i in 0 until deferredNumbers.count) {
                val line = deferredNumbers.lines[i]
                val top = deferredNumbers.tops[i]
                val num = numberLayoutCache.getOrPut(line) { textMeasurer.measure((line + 1).toString(), numberStyle) }
                val numTop = top + (refBaselinePx - num.firstBaseline)
                drawText(
                    num,
                    color = colors.gutterForeground,
                    topLeft = Offset(gutterWidthPx - padXPx - num.size.width - gutterScroll, numTop)
                )
            }
        }
    }
}

/**
 * 只画光标线的独立图层，叠在 [EditorCanvas] 之上。光标位置随滚动 / 光标移动在 draw 阶段实时计算（仅这根细线
 * 重绘）；闪烁 [caretVisible]（= blink）在 graphicsLayer 的 alpha 里读取——每 500ms 翻转只更新该层 alpha
 * （layer 属性 / 合成），不重放正文画布整块的 drawText / gutter / 行号。无选择时才画（有选择时画布画选区、不画光标）。
 * 坐标算法与移除前 EditorCanvas 内的光标段完全一致。
 *
 * 双指缩放预览（[previewScale] != 1f）：本层不参与正文的缩放变换，若照旧画光标会与缩放中的正文脱节，故预览期
 * 直接不画；松手提交后按新布局重新出现，位置正确。
 */
@Composable
internal fun CursorOverlay(
    engine: EditorEngine,
    colors: EditorColors,
    caretVisible: () -> Boolean,
    scrollX: () -> Float,
    scrollY: () -> Float,
    lineTopPx: (Int) -> Float,
    refBaselinePx: Float,
    layoutFor: (Int) -> TextLayoutResult?,
    charW: Float,
    isGridLine: (Int) -> Boolean,
    gridRefBaseline: Float,
    gridRefCursorTop: Float,
    gridRefCursorBottom: Float,
    gutterWidthPx: Float,
    padXPx: Float,
    modifier: Modifier = Modifier,
    previewScale: () -> Float = { 1f },
) {
    Canvas(modifier.graphicsLayer { alpha = if (caretVisible()) 1f else 0f }) {
        if (previewScale() != 1f) return@Canvas // 缩放预览期不画光标：正文在缩放、光标会脱节
        val sel = engine.selection
        if (!sel.isEmpty) return@Canvas // 有选择时不画光标：画布已画选区覆盖层
        val sX = scrollX()
        val sY = scrollY()
        val textX = gutterWidthPx + padXPx - sX
        val cLine = sel.start.line
        val col = sel.start.column.coerceIn(0, engine.buffer.lineLength(cLine))
        if (isGridLine(cLine)) {
            val textTop = lineTopPx(cLine) - sY + (refBaselinePx - gridRefBaseline)
            val x = textX + col * charW
            drawLine(
                colors.cursor,
                Offset(x, textTop + gridRefCursorTop + 1f),
                Offset(x, textTop + gridRefCursorBottom - 1f),
                strokeWidth = 2.5f
            )
        } else {
            val layout = layoutFor(cLine) ?: return@Canvas
            val textTop = lineTopPx(cLine) - sY + (refBaselinePx - layout.firstBaseline)
            val cr = layout.getCursorRect(col)
            drawLine(
                colors.cursor,
                Offset(textX + cr.left, textTop + cr.top + 1f),
                Offset(textX + cr.left, textTop + cr.bottom - 1f),
                strokeWidth = 2.5f
            )
        }
    }
}

private class DeferredLineNumbers {
    var count = 0
        private set
    var lines = IntArray(64)
        private set
    var tops = FloatArray(64)
        private set

    fun clear() {
        count = 0
    }

    fun add(line: Int, top: Float) {
        if (count == lines.size) {
            val newCap = lines.size * 2
            lines = lines.copyOf(newCap)
            tops = tops.copyOf(newCap)
        }
        lines[count] = line
        tops[count] = top
        count++
    }
}
