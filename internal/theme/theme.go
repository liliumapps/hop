// Package theme holds hop's colours for dark and light terminals. Set picks
// one before anything is drawn; every renderer reads the active palette.
package theme

import (
	"fmt"
	"strconv"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"
)

// Palette is one set of colours, as "#RRGGBB".
type Palette struct {
	Dark bool

	Accent, AccentDeep         string // focus and selection
	SelBg, SelFg               string // focused selection
	SelSub, SelMuted           string // secondary text on it
	QuietBg, TabBg             string // unfocused selection, active tab
	Text, Dim, Dimmer          string
	Border, BoxBorder          string
	Green, Yellow, Red         string
	Cyan, Orange, Blue         string
	Gutter, Meta, Empty        string // diff gutter, meta lines, missing side
	AddBg, DelBg               string
	AddEmph, DelEmph           string
	HunkBg, HunkFg             string
	FileBg, FileFg             string
	CursorLine, RangeLine      string // line under the cursor, selected lines
	RangeGutterBg, RangeGutter string
	HitBg, HitFg               string // search matches
	HitGutterBg, HitGutterFg   string
	CodeFg, CodeBg             string // inline code in Markdown
	Quote, Comment             string
	chroma                     string
}

var dark = Palette{
	Dark:   true,
	Accent: "#C39BFF", AccentDeep: "#7C4DFF",
	SelBg: "#4321A8", SelFg: "#F5F0FF", SelSub: "#D4C9F2", SelMuted: "#B4A6DE",
	QuietBg: "#251F38", TabBg: "#2E2252",
	Text: "#E6E1F0", Dim: "#9A92B0", Dimmer: "#7A7292",
	Border: "#3D3652", BoxBorder: "#6B6482",
	Green: "#7CD992", Yellow: "#F2C97D", Red: "#F07685",
	Cyan: "#7CE0F3", Orange: "#F0A66E", Blue: "#8FB4FF",
	Gutter: "#625A78", Meta: "#9696A0", Empty: "#1A1A20",
	AddBg: "#142E1E", DelBg: "#3A161C", AddEmph: "#24603A", DelEmph: "#76242E",
	HunkBg: "#241E36", HunkFg: "#AA96E1", FileBg: "#302848", FileFg: "#CDB9FF",
	CursorLine: "#2C263E", RangeLine: "#2A204A", RangeGutterBg: "#34246E", RangeGutter: "#D2C3FF",
	HitBg: "#8C6914", HitFg: "#FFFADC", HitGutterBg: "#5A4614", HitGutterFg: "#FFE178",
	CodeFg: "#FFB86C", CodeBg: "#2A243B", Quote: "#B8B2CC",
	Comment: "#A3A9C9", // Dracula's comment blue disappears on red and green rows
	chroma:  "dracula",
}

var light = Palette{
	Accent: "#6B35D9", AccentDeep: "#7C4DFF",
	SelBg: "#DCD0FB", SelFg: "#1E1033", SelSub: "#4A4063", SelMuted: "#574D70",
	QuietBg: "#F0ECFA", TabBg: "#DDD2F7",
	Text: "#231A33", Dim: "#5E5673", Dimmer: "#7A728E",
	Border: "#CFC8DE", BoxBorder: "#8D84A3",
	Green: "#146B2E", Yellow: "#7A4E00", Red: "#B31B33",
	Cyan: "#0A6075", Orange: "#B04A00", Blue: "#1F5FBF",
	Gutter: "#8D84A3", Meta: "#5E5673", Empty: "#EFECF5",
	AddBg: "#DDF5E3", DelBg: "#FCE1E4", AddEmph: "#A6E3B6", DelEmph: "#F6B3BC",
	HunkBg: "#ECE6F9", HunkFg: "#5B3FA8", FileBg: "#DDD2F7", FileFg: "#3E1F96",
	CursorLine: "#E6DEF8", RangeLine: "#DCD0F7", RangeGutterBg: "#C9B6F5", RangeGutter: "#2E1470",
	HitBg: "#FFDF6B", HitFg: "#3A2A00", HitGutterBg: "#FFE999", HitGutterFg: "#5A4200",
	CodeFg: "#9A3F00", CodeBg: "#ECE6F5", Quote: "#5E5673",
	Comment: "#57606A",
	chroma:  "github",
}

var active = dark

// Set makes the dark or light palette active.
func Set(isDark bool) {
	active = light
	if isDark {
		active = dark
	}
}

// P is the active palette.
func P() Palette { return active }

// RGB splits "#RRGGBB".
func RGB(hex string) (r, g, b uint8) {
	n, _ := strconv.ParseUint(hex[1:], 16, 32)
	return uint8(n >> 16), uint8(n >> 8), uint8(n)
}

// Reset ends any styling.
const Reset = "\x1b[0m"

// Fg and Bg are the escape codes for a colour.
func Fg(hex string) string {
	r, g, b := RGB(hex)
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func Bg(hex string) string {
	r, g, b := RGB(hex)
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

// Paint wraps s in a foreground colour.
func Paint(hex, s string) string { return Fg(hex) + s + Reset }

// Bold is Paint in bold.
func Bold(hex, s string) string { return Fg(hex) + "\x1b[1m" + s + Reset }

// Token is the syntax colour of a token type.
func Token(t chroma.TokenType) chroma.StyleEntry {
	e := styles.Get(active.chroma).Get(t)
	if t.InCategory(chroma.Comment) {
		e.Colour = chroma.MustParseColour(active.Comment)
	}
	return e
}
