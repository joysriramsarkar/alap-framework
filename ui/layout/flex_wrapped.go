package layout

import (
	"strings"

	"github.com/joysriramsarkar/alap-framework/ui/engine"
)

type wrappedFlexLine struct {
	children  []*engine.WidgetNode
	sizes     []engine.Rect
	crossSize float64
}

func layoutFlexWrappedContent(node *engine.WidgetNode, contentRect engine.Rect, dir FlexDirection) {
	row := flexRow(dir)
	availableMain := contentRect.Height
	availableCross := contentRect.Width
	if row {
		availableMain = contentRect.Width
		availableCross = contentRect.Height
	}
	mainSpacing := layoutFloat(node, 0, "spacing", "gap")
	crossSpacing := mainSpacing
	if row {
		mainSpacing = layoutFloat(node, mainSpacing, "columnGap", "column-gap")
		crossSpacing = layoutFloat(node, crossSpacing, "rowGap", "row-gap")
	} else {
		mainSpacing = layoutFloat(node, mainSpacing, "rowGap", "row-gap")
		crossSpacing = layoutFloat(node, crossSpacing, "columnGap", "column-gap")
	}
	if mainSpacing < 0 {
		mainSpacing = 0
	}
	if crossSpacing < 0 {
		crossSpacing = 0
	}
	measuredChildren := append([]*engine.WidgetNode(nil), node.Children...)
	if dir == FlexDirectionRowReverse || dir == FlexDirectionColumnReverse {
		reverseWidgetChildren(measuredChildren)
	}
	measuredSizes := make([]engine.Rect, len(measuredChildren))
	for i, child := range measuredChildren {
		measuredSizes[i] = measureWrappedChild(child, dir, availableMain, availableCross)
	}
	lines := []wrappedFlexLine{}
	current := wrappedFlexLine{}
	currentMain := 0.0
	flush := func() {
		if len(current.children) == 0 {
			return
		}
		current.crossSize = lineCrossSize(current, dir)
		lines = append(lines, current)
		current = wrappedFlexLine{}
		currentMain = 0
	}
	for i, child := range measuredChildren {
		size := measuredSizes[i]
		mainSize := size.Height
		if row {
			mainSize = size.Width
		}
		addition := mainSize
		if len(current.children) > 0 {
			addition += mainSpacing
		}
		if len(current.children) > 0 && currentMain+addition > availableMain {
			flush()
		}
		if len(current.children) == 0 {
			addition = mainSize
		}
		current.children = append(current.children, child)
		current.sizes = append(current.sizes, size)
		currentMain += addition
	}
	flush()
	if len(lines) == 0 {
		return
	}
	if flexWrapReverseEnabled(node) {
		reverseWrappedLines(lines)
	}

	justify := parseJustifyContent(node.Props["justifyContent"])
	inheritedAlign := parseAlignItems(node.Props["alignItems"])
	alignContent := strings.ToLower(strings.ReplaceAll(layoutString(node, "alignContent", "align-content"), "_", "-"))
	if alignContent == "start" {
		alignContent = "flex-start"
	}
	if alignContent == "end" {
		alignContent = "flex-end"
	}
	if alignContent == "" {
		alignContent = "flex-start"
	}
	totalCross := 0.0
	for i, line := range lines {
		if i > 0 {
			totalCross += crossSpacing
		}
		totalCross += line.crossSize
	}
	curCross := contentRect.X
	if !row {
		curCross = contentRect.Y
	}
	curCross += contentCrossOffset(availableCross-totalCross, len(lines), alignContent)
	lineCrossSpacing := crossSpacing
	if extra := availableCross - totalCross; extra > 0 && len(lines) > 1 {
		switch alignContent {
		case "space-between":
			lineCrossSpacing += extra / float64(len(lines)-1)
		case "space-around":
			adjustment := extra / float64(len(lines))
			curCross += adjustment / 2
			lineCrossSpacing += adjustment
		case "space-evenly":
			adjustment := extra / float64(len(lines)+1)
			curCross += adjustment
			lineCrossSpacing += adjustment
		}
	} // contentCrossOffset already applies flex-start/end/center; avoid double offsets for space-*.
	if strings.HasPrefix(alignContent, "space-") {
		curCross = contentCrossStart(contentRect, row)
		if alignContent == "space-between" {
		} else if alignContent == "space-around" {
			curCross += (availableCross - totalCross) / float64(len(lines)) / 2
		} else if alignContent == "space-evenly" {
			curCross += (availableCross - totalCross) / float64(len(lines)+1)
		}
	}
	if alignContent == "stretch" && len(lines) > 0 {
		extra := availableCross - totalCross
		if extra > 0 {
			addition := extra / float64(len(lines))
			for i := range lines {
				lines[i].crossSize += addition
			}
		}
	}

	for _, line := range lines {
		n := len(line.children)
		sizes := append([]engine.Rect(nil), line.sizes...)
		totalSpacing := mainSpacing * float64(n-1)
		if totalSpacing < 0 {
			totalSpacing = 0
		}
		totalMain := 0.0
		totalGrow := 0.0
		for i, size := range sizes {
			if row {
				totalMain += size.Width
			} else {
				totalMain += size.Height
			}
			totalGrow += layoutFloat(line.children[i], 0, "flexGrow", "flex-grow")
			if line.children[i].Type == "Spacer" {
				totalGrow += 1
			}
		}
		if overflow := totalMain + totalSpacing - availableMain; overflow > 0 && totalGrow == 0 {
			shrinkMainAxis(line.children, sizes, overflow, dir)
			totalMain = 0
			for _, size := range sizes {
				if row {
					totalMain += size.Width
				} else {
					totalMain += size.Height
				}
			}
		}
		remainingMain := availableMain - totalMain - totalSpacing
		if remainingMain < 0 {
			remainingMain = 0
		}
		leading := 0.0
		itemSpacing := mainSpacing
		if totalGrow == 0 {
			switch justify {
			case JustifyCenter:
				leading = remainingMain / 2
			case JustifyFlexEnd:
				leading = remainingMain
			case JustifySpaceBetween:
				if n > 1 {
					itemSpacing += remainingMain / float64(n-1)
				}
			case JustifySpaceAround:
				adjustment := remainingMain / float64(n)
				leading += adjustment / 2
				itemSpacing += adjustment
			case JustifySpaceEvenly:
				adjustment := remainingMain / float64(n+1)
				leading += adjustment
				itemSpacing += adjustment
			}
		} else { /* grow fills free space */
		}
		if totalGrow > 0 && remainingMain > 0 {
			for i, child := range line.children {
				grow := layoutFloat(child, 0, "flexGrow", "flex-grow")
				if child.Type == "Spacer" {
					grow++
				}
				if grow <= 0 {
					continue
				}
				allocation := remainingMain * grow / totalGrow
				if row {
					newSize := layoutClamp(sizes[i].Width+allocation, childMinMain(child, dir), childMaxMain(child, dir))
					sizes[i].Width = newSize
				} else {
					newSize := layoutClamp(sizes[i].Height+allocation, childMinMain(child, dir), childMaxMain(child, dir))
					sizes[i].Height = newSize
				}
			}
		}
		crossSize := line.crossSize
		alignmentBaseline := false
		maxBaseline := 0.0
		maxDescent := 0.0
		for i, child := range line.children {
			if itemAlign(child, inheritedAlign) == AlignBaseline {
				alignmentBaseline = true
				baseline := baselineOf(child, sizes[i].Height)
				if baseline > maxBaseline {
					maxBaseline = baseline
				}
				if sizes[i].Height-baseline > maxDescent {
					maxDescent = sizes[i].Height - baseline
				}
			}
		}
		if row && alignmentBaseline && maxBaseline+maxDescent > crossSize {
			crossSize = maxBaseline + maxDescent
		}
		mainStart := contentRect.X
		if !row {
			mainStart = contentRect.Y
		}
		curMain := mainStart + leading
		for i, child := range line.children {
			size := sizes[i]
			alignment := itemAlign(child, inheritedAlign)
			mainSize := size.Height
			crossItemSize := size.Width
			if row {
				mainSize = size.Width
				crossItemSize = size.Height
			}
			if alignment == AlignStretch {
				crossItemSize = layoutClamp(crossSize, childMinCross(child, dir), childMaxCross(child, dir))
				if row {
					size.Height = crossItemSize
				} else {
					size.Width = crossItemSize
				}
			}
			crossOffset := 0.0
			switch alignment {
			case AlignCenter:
				crossOffset = (crossSize - crossItemSize) / 2
			case AlignFlexEnd:
				crossOffset = crossSize - crossItemSize
			case AlignBaseline:
				if row {
					crossOffset = maxBaseline - baselineOf(child, size.Height)
				}
			}
			var itemX, itemY float64
			if row {
				itemX = curMain
				itemY = curCross + crossOffset
			} else {
				itemX = curCross + crossOffset
				itemY = curMain
			}
			childRect := engine.Rect{X: itemX, Y: itemY, Width: size.Width, Height: size.Height}
			child.Bounds = childRect
			LayoutNode(child, childRect)
			curMain += mainSize + itemSpacing
		}
		curCross += crossSize + lineCrossSpacing
	}
}

func measureWrappedChild(child *engine.WidgetNode, dir FlexDirection, availableMain, availableCross float64) engine.Rect {
	if child == nil {
		return engine.Rect{}
	}
	width := measureChildWidth(child, availableCross)
	height := measureChildHeight(child, availableCross)
	if flexRow(dir) {
		width = measureChildWidth(child, availableMain)
		height = measureChildHeight(child, availableCross)
		if value := layoutFloat(child, -1, "height"); value > 0 {
			height = value
		}
	} else {
		height = measureChildHeight(child, availableMain)
		width = measureChildWidth(child, availableCross)
		if value := layoutFloat(child, -1, "width"); value > 0 {
			width = value
		}
	}
	mainSize := height
	if flexRow(dir) {
		mainSize = width
	}
	if value := layoutFloat(child, -1, "flexBasis", "flex-basis"); value >= 0 {
		if flexRow(dir) {
			width = value
			mainSize = width
		} else {
			height = value
			mainSize = height
		}
	}
	if flexRow(dir) {
		width = layoutClamp(width, childMinMain(child, dir), childMaxMain(child, dir))
		height = layoutClamp(height, childMinCross(child, dir), childMaxCross(child, dir))
		_ = mainSize
	} else {
		height = layoutClamp(height, childMinMain(child, dir), childMaxMain(child, dir))
		width = layoutClamp(width, childMinCross(child, dir), childMaxCross(child, dir))
		_ = mainSize
	}
	return engine.Rect{Width: width, Height: height}
}

func reverseWrappedLines(lines []wrappedFlexLine) {
	for left, right := 0, len(lines)-1; left < right; left, right = left+1, right-1 {
		lines[left], lines[right] = lines[right], lines[left]
	}
}

func lineCrossSize(line wrappedFlexLine, dir FlexDirection) float64 {
	maxCross := 0.0
	for _, size := range line.sizes {
		cross := size.Width
		if flexRow(dir) {
			cross = size.Height
		}
		if cross > maxCross {
			maxCross = cross
		}
	}
	return maxCross
}
func contentCrossOffset(extra float64, lines int, alignContent string) float64 {
	if extra <= 0 || lines == 0 {
		return 0
	}
	switch alignContent {
	case "flex-end":
		return extra
	case "center":
		return extra / 2
	}
	return 0
}
func contentCrossStart(content engine.Rect, row bool) float64 {
	if row {
		return content.X
	}
	return content.Y
}
