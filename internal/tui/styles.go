package tui

import (
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/theme"
)

// Colours and styles, set from the active theme. Violet marks what has
// the focus or is selected, and the headings that group a list; everything else is neutral or a state colour.
var (
	cSelBg, cSelFg, cSelSubFg, cSelMutedFg, cUnfocusedBg lipgloss.Color
	cDim, cDimmer                                        lipgloss.Color

	sTitle, sTitleDim, sDim, sDimmer, sText    lipgloss.Style
	sSel, sSelMuted, sUnfocusedSel, sTabActive lipgloss.Style
	sGreen, sYellow, sRed, sCyan, sOrange      lipgloss.Style
	sNew                                       lipgloss.Style // upstream commits fetched since the repo was opened
	sAccent, sSection, sKey, sErr              lipgloss.Style
	sDivider, sBox                             lipgloss.Style
)

func init() { applyTheme() }

// UseTheme picks the dark or light palette for every part of the interface.
func UseTheme(dark bool) {
	theme.Set(dark)
	diffview.UseTheme()
	applyTheme()
}

func applyTheme() {
	p := theme.P()
	c := func(hex string) lipgloss.Color { return lipgloss.Color(hex) }
	fg := func(hex string) lipgloss.Style { return lipgloss.NewStyle().Foreground(c(hex)) }

	cSelBg, cSelFg, cSelSubFg, cSelMutedFg = c(p.SelBg), c(p.SelFg), c(p.SelSub), c(p.SelMuted)
	cUnfocusedBg, cDim, cDimmer = c(p.QuietBg), c(p.Dim), c(p.Dimmer)

	sTitle = fg(p.Accent).Bold(true)
	sTitleDim = fg(p.Dim).Bold(true)
	sText = fg(p.Text)
	sDim, sDimmer = fg(p.Dim), fg(p.Dimmer)
	sSel = lipgloss.NewStyle().Foreground(cSelFg).Background(cSelBg)
	sSelMuted = lipgloss.NewStyle().Foreground(cSelMutedFg).Background(cSelBg)
	sUnfocusedSel = lipgloss.NewStyle().Background(cUnfocusedBg)
	sTabActive = fg(p.Text).Background(c(p.TabBg)).Bold(true)
	sGreen, sYellow, sRed, sCyan, sOrange = fg(p.Green), fg(p.Yellow), fg(p.Red), fg(p.Cyan), fg(p.Orange)
	sNew = fg(p.Red).Bold(true)
	sAccent = fg(p.Accent)
	sSection = fg(p.Accent).Bold(true)
	sKey = fg(p.Text).Bold(true)
	sErr = fg(p.Red)
	sDivider = fg(p.Border)
	sBox = fg(p.BoxBorder)
}

// newInput is a text input whose placeholder is readable on any background.
func newInput() textinput.Model {
	ti := textinput.New()
	ti.PlaceholderStyle = sDimmer
	return ti
}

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
	return sTitleDim
}
