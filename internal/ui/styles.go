package ui

import (
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// A fixed dark theme modelled on GitHub's dark diff view. Every cell is
// painted, so the terminal's own background never shows through.
var (
	bg          = lipgloss.Color("#161b22") // app background
	barBg       = lipgloss.Color("#21262d") // status bar, diff title
	topBg       = lipgloss.Color("#0d1117") // the header, darker so it stands apart from the diff title
	fg          = lipgloss.Color("#e6edf3")
	muted       = lipgloss.Color("#7d8590")
	faint       = lipgloss.Color("#484f58")
	accent      = lipgloss.Color("#58a6ff")
	green       = lipgloss.Color("#3fb950")
	red         = lipgloss.Color("#f85149")
	yellow      = lipgloss.Color("#d29922")
	purple      = lipgloss.Color("#a371f7")
	white       = lipgloss.Color("#ffffff")
	addBg       = lipgloss.Color("#1b3526")
	addNumBg    = lipgloss.Color("#25592f")
	delBg       = lipgloss.Color("#3a1e24")
	delNumBg    = lipgloss.Color("#6b2a30")
	addStagedBg = lipgloss.Color("#24482f") // a staged change: brighter than one that isn't
	delStagedBg = lipgloss.Color("#4d262d")
	offNumBg    = lipgloss.Color("#262c36") // gutter of a change that isn't staged
	expBg       = lipgloss.Color("#172a45")
	expNumBg    = lipgloss.Color("#1f3d6b")
	expFg       = lipgloss.Color("#79c0ff")
	cursorBg    = lipgloss.Color("#1f6feb")
	selBg       = lipgloss.Color("#1c3151")
	selDimBg    = lipgloss.Color("#262c36")
	idleSelBg   = lipgloss.Color("#182a42") // the selection in a list without focus: blue, unlike the stripes
	idleMark    = lipgloss.Color("#3a6ea5")
	stripeBg    = lipgloss.Color("#1f252e") // every other commit in History
	textSelBg   = lipgloss.Color("#264f78") // text selected with the mouse
	errFg       = lipgloss.Color("#ff7b72")
	branchBg    = lipgloss.Color("#1c2d45")
	boxBorder   = lipgloss.Color("#30363d")
	codeBg      = lipgloss.Color("#0d1117") // code blocks in the Markdown preview

	base        = lipgloss.NewStyle().Background(bg).Foreground(fg)
	bar         = lipgloss.NewStyle().Background(barBg).Foreground(fg)
	dimStyle    = base.Foreground(muted)
	sepStyle    = base.Foreground(boxBorder)
	topBar      = lipgloss.NewStyle().Background(topBg).Foreground(fg)
	branchSt    = lipgloss.NewStyle().Background(branchBg).Foreground(expFg).Padding(0, 1)
	markerStyle = base.Foreground(accent)
	statusBar   = topBar
	errStyle    = statusBar.Foreground(errFg)
	okStyle     = statusBar.Foreground(green)
	globalKeySt = bar.Foreground(accent).Bold(true)
	selectSt    = lipgloss.NewStyle().Background(textSelBg).Foreground(white)

	statusColors = map[byte]lipgloss.Color{
		'M': yellow, 'T': yellow, 'A': green, '?': green, 'D': red, 'U': red, 'R': purple, 'C': purple,
	}
)

func init() {
	// Windows Terminal supports 24-bit color but doesn't advertise it, so
	// without this the theme gets rounded to the harsh 256-color palette.
	if os.Getenv("COLORTERM") == "truecolor" || os.Getenv("COLORTERM") == "24bit" || os.Getenv("WT_SESSION") != "" {
		lipgloss.SetColorProfile(termenv.TrueColor)
	}
}
