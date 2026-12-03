package tui

import "github.com/charmbracelet/lipgloss"

// Lilium violet palette with plain 256-colour status colours.
var (
	cAccent  = lipgloss.Color("#C39BFF")
	cAccent2 = lipgloss.Color("#7C4DFF")
	cSelBg   = lipgloss.Color("#4321A8")
	cSelFg   = lipgloss.Color("231")
	cDim     = lipgloss.Color("244")
	cDimmer  = lipgloss.Color("240")
	cGreen   = lipgloss.Color("114")
	cYellow  = lipgloss.Color("221")
	cRed     = lipgloss.Color("203")
	cCyan    = lipgloss.Color("80")
	cOrange  = lipgloss.Color("215")

	sTitle    = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sDim      = lipgloss.NewStyle().Foreground(cDim)
	sDimmer   = lipgloss.NewStyle().Foreground(cDimmer)
	sSel      = lipgloss.NewStyle().Foreground(cSelFg).Background(cSelBg)
	sGreen    = lipgloss.NewStyle().Foreground(cGreen)
	sYellow   = lipgloss.NewStyle().Foreground(cYellow)
	sRed      = lipgloss.NewStyle().Foreground(cRed)
	sCyan     = lipgloss.NewStyle().Foreground(cCyan)
	sOrange   = lipgloss.NewStyle().Foreground(cOrange)
	sAccent   = lipgloss.NewStyle().Foreground(cAccent)
	sSection  = lipgloss.NewStyle().Foreground(cAccent).Bold(true)
	sKey      = lipgloss.NewStyle().Foreground(cAccent)
	sErr      = lipgloss.NewStyle().Foreground(cRed)
	sDivider  = lipgloss.NewStyle().Foreground(cDimmer)
	sKindRepo = lipgloss.NewStyle().Foreground(cGreen)
	sKindUnit = lipgloss.NewStyle().Foreground(cCyan)
	sKindGrp  = lipgloss.NewStyle().Foreground(cOrange)
)
