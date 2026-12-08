package tui

import "github.com/charmbracelet/lipgloss"

// Harmonized Lilium violet truecolor palette (matching diffview & preview).
var (
	cAccent      = lipgloss.Color("#C39BFF") // primary violet accent
	cAccent2     = lipgloss.Color("#7C4DFF") // deeper violet (modal borders)
	cSelBg       = lipgloss.Color("#4321A8") // active focused selection highlight
	cSelFg       = lipgloss.Color("#F5F0FF") // primary text on active selection
	cSelSubFg    = lipgloss.Color("#D4C9F2") // secondary text on active selection
	cSelMutedFg  = lipgloss.Color("#B4A6DE") // muted text on active selection
	cUnfocusedBg = lipgloss.Color("#251F38") // quiet tint for unfocused pane selection
	cTabActiveBg = lipgloss.Color("#2E2252") // active top-bar tab pill

	cDim    = lipgloss.Color("#9A92B0") // secondary labels, paths, metadata
	cDimmer = lipgloss.Color("#6B6482") // quiet hints, muted paths
	cBorder = lipgloss.Color("#3D3652") // hairline rules & vertical pane divider

	cGreen  = lipgloss.Color("#7CD992")
	cYellow = lipgloss.Color("#F2C97D")
	cRed    = lipgloss.Color("#F07685")
	cCyan   = lipgloss.Color("#7CE0F3")
	cOrange = lipgloss.Color("#F0A66E")

	sTitle        = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sTitleDim     = lipgloss.NewStyle().Foreground(cDim).Bold(true)
	sDim          = lipgloss.NewStyle().Foreground(cDim)
	sDimmer       = lipgloss.NewStyle().Foreground(cDimmer)
	sSel          = lipgloss.NewStyle().Foreground(cSelFg).Background(cSelBg)
	sSelMuted     = lipgloss.NewStyle().Foreground(cSelMutedFg).Background(cSelBg)
	sUnfocusedSel = lipgloss.NewStyle().Background(cUnfocusedBg)
	sTabActive    = lipgloss.NewStyle().Foreground(cSelFg).Background(cTabActiveBg).Bold(true)
	sGreen        = lipgloss.NewStyle().Foreground(cGreen)
	sYellow       = lipgloss.NewStyle().Foreground(cYellow)
	sRed          = lipgloss.NewStyle().Foreground(cRed)
	sNew          = lipgloss.NewStyle().Foreground(cRed).Bold(true) // upstream commits fetched since the repo was opened
	sCyan         = lipgloss.NewStyle().Foreground(cCyan)
	sOrange       = lipgloss.NewStyle().Foreground(cOrange)
	sAccent       = lipgloss.NewStyle().Foreground(cAccent)
	sSection      = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sSectionDim   = lipgloss.NewStyle().Foreground(cDim).Bold(true)
	sKey          = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sErr          = lipgloss.NewStyle().Foreground(cRed)
	sDivider      = lipgloss.NewStyle().Foreground(cBorder)
	sKindRepo     = lipgloss.NewStyle().Foreground(cGreen)
	sKindUnit     = lipgloss.NewStyle().Foreground(cCyan)
	sKindGrp      = lipgloss.NewStyle().Foreground(cOrange)
)

func paneTitleStyle(focused bool) lipgloss.Style {
	if focused {
		return sTitle
	}
	return sTitleDim
}

func sideHeaderStyle(focused bool) lipgloss.Style {
	if focused {
		return sSection
	}
	return sSectionDim
}
