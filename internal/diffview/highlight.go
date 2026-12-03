package diffview

import (
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// maxHighlight caps highlighted lines per diff so huge diffs stay fast.
const maxHighlight = 5000

// rgb is a 24-bit colour; ok is false for "terminal default".
type rgb struct {
	r, g, b uint8
	ok      bool
}

type span struct {
	text string
	fg   rgb
	bold bool
}

var style = styles.Get("dracula")

// Highlight colours the diff's lines by the language of filename and marks
// word-level changes. Unknown languages stay plain.
func (d *Diff) Highlight(filename string) {
	d.markWords()
	lexer := lexers.Match(filename)
	if lexer == nil || d.Added+d.Removed > maxHighlight {
		return
	}
	lexer = chroma.Coalesce(lexer)
	for hi := range d.Hunks {
		h := &d.Hunks[hi]
		// Tokenise each side as a whole so multi-line strings and comments
		// keep their colour; then split the tokens back into lines.
		var oldIdx, newIdx []int
		var oldText, newText []string
		for i, l := range h.Lines {
			if l.Kind != Add {
				oldIdx = append(oldIdx, i)
				oldText = append(oldText, l.Text)
			}
			if l.Kind != Del {
				newIdx = append(newIdx, i)
				newText = append(newText, l.Text)
			}
		}
		newSpans := tokenize(lexer, newText)
		for k, i := range newIdx {
			h.Lines[i].spans = newSpans[k]
		}
		oldSpans := tokenize(lexer, oldText)
		for k, i := range oldIdx {
			if h.Lines[i].Kind == Del {
				h.Lines[i].spans = oldSpans[k]
			}
		}
	}
}

func tokenize(lexer chroma.Lexer, lines []string) [][]span {
	out := make([][]span, len(lines))
	if len(lines) == 0 {
		return out
	}
	it, err := lexer.Tokenise(nil, strings.Join(lines, "\n")+"\n")
	if err != nil {
		return out
	}
	li := 0
	for tok := it(); tok != chroma.EOF; tok = it() {
		e := style.Get(tok.Type)
		sp := span{bold: e.Bold == chroma.Yes}
		if e.Colour.IsSet() {
			sp.fg = rgb{e.Colour.Red(), e.Colour.Green(), e.Colour.Blue(), true}
		}
		parts := strings.Split(tok.Value, "\n")
		for pi, part := range parts {
			if pi > 0 {
				li++
			}
			if li >= len(out) {
				return out
			}
			if part != "" {
				s := sp
				s.text = part
				out[li] = append(out[li], s)
			}
		}
	}
	return out
}
