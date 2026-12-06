package preview

import (
	"archive/zip"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRenderMarkdownGlamourOutlineLinksRaw(t *testing.T) {
	dir := t.TempDir()
	md := "# Architecture\n\nSee [model](internal/tui/model.go#L42) for details.\n\n## Renderers\n\n- [x] Markdown\n- [ ] More\n\n```go\nfunc main() {}\n```\n"
	p := writeTestFile(t, dir, "PLAN.md", []byte(md))

	doc, err := Render(context.Background(), p, "PLAN.md", Options{Width: 80, Height: 30})
	if err != nil {
		t.Fatalf("Render md: %v", err)
	}
	if doc.Kind != "Markdown" || !doc.Rendered || !doc.CanToggleRaw {
		t.Fatalf("unexpected doc metadata: kind=%q rendered=%v canRaw=%v", doc.Kind, doc.Rendered, doc.CanToggleRaw)
	}
	if len(doc.Outline) != 2 || doc.Outline[0].Title != "Architecture" || doc.Outline[1].Title != "Renderers" {
		t.Errorf("outline = %+v", doc.Outline)
	}
	if len(doc.Links) != 1 || doc.Links[0].Target != "internal/tui/model.go" || doc.Links[0].Line != 42 {
		t.Errorf("links = %+v", doc.Links)
	}
	joined := doc.RangeText(0, doc.Len()-1)
	if !strings.Contains(joined, "Architecture") || !strings.Contains(joined, "[✓]") {
		t.Errorf("rendered markdown missing content:\n%s", joined)
	}

	// Raw toggle shows source lines with line numbers.
	raw, err := Render(context.Background(), p, "PLAN.md", Options{Width: 80, Height: 30, Raw: true})
	if err != nil {
		t.Fatalf("Render raw md: %v", err)
	}
	if raw.Rendered || raw.NumWidth == 0 || !raw.CanToggleRaw {
		t.Errorf("raw md flags wrong: rendered=%v numW=%d canRaw=%v", raw.Rendered, raw.NumWidth, raw.CanToggleRaw)
	}
	if text, ln := raw.TextAt(0); text != "# Architecture" || ln != 1 {
		t.Errorf("raw line 0 = %q line %d", text, ln)
	}
}

func TestRenderCodeWrapSearchSnippet(t *testing.T) {
	dir := t.TempDir()
	code := "package demo\n\nfunc Hello(name string) string {\n\treturn \"hello \" + name\n}\n"
	p := writeTestFile(t, dir, "demo.go", []byte(code))

	doc, err := Render(context.Background(), p, "demo.go", Options{Width: 80, Height: 20})
	if err != nil {
		t.Fatalf("Render go: %v", err)
	}
	if doc.Kind != "Go" || doc.NumWidth == 0 || doc.Lang != "go" {
		t.Fatalf("go doc = kind:%q numW:%d lang:%q", doc.Kind, doc.NumWidth, doc.Lang)
	}
	if len(doc.Outline) != 1 || doc.Outline[0].Title != "Hello" || doc.Outline[0].LineNo != 3 {
		t.Errorf("go outline = %+v", doc.Outline)
	}
	if hits := doc.Search("hello"); len(hits) != 2 {
		t.Errorf("Search(hello) = %v, want 2 hits", hits)
	}
	if ref := doc.FormatRangeRef(2, 4); ref != "demo.go:3-5" {
		t.Errorf("FormatRangeRef = %q", ref)
	}
	snip := doc.FormatSnippet(2, 4)
	if !strings.Contains(snip, "`demo.go:3-5`") || !strings.Contains(snip, "```go") {
		t.Errorf("FormatSnippet:\n%s", snip)
	}
}

func TestRenderJSONJSONLCSVLog(t *testing.T) {
	dir := t.TempDir()

	// Minified JSON becomes pretty-printed with top-level key outline.
	jp := writeTestFile(t, dir, "pkg.json", []byte(`{"name":"hop","version":"2.0"}`))
	jdoc, err := Render(context.Background(), jp, "pkg.json", Options{Width: 80})
	if err != nil || jdoc.Kind != "JSON" || !jdoc.Rendered || jdoc.Len() < 4 {
		t.Fatalf("JSON render failed: err=%v kind=%q len=%d", err, jdoc.Kind, jdoc.Len())
	}
	if len(jdoc.Outline) != 2 {
		t.Errorf("JSON outline = %+v", jdoc.Outline)
	}

	// JSONL renders numbered blocks.
	jlp := writeTestFile(t, dir, "events.jsonl", []byte("{\"type\":\"start\"}\n{\"type\":\"end\"}\n"))
	jldoc, err := Render(context.Background(), jlp, "events.jsonl", Options{Width: 80})
	if err != nil || jldoc.Kind != "JSONL" || len(jldoc.Outline) != 2 {
		t.Fatalf("JSONL render: err=%v kind=%q outline=%+v", err, jldoc.Kind, jldoc.Outline)
	}

	// CSV renders an aligned table.
	cp := writeTestFile(t, dir, "metrics.csv", []byte("name,score\nalpha,99.5\nbeta,42\n"))
	cdoc, err := Render(context.Background(), cp, "metrics.csv", Options{Width: 80})
	if err != nil || cdoc.Kind != "CSV" || !strings.Contains(cdoc.RangeText(0, cdoc.Len()-1), "┌") {
		t.Fatalf("CSV render: err=%v kind=%q", err, cdoc.Kind)
	}

	// Log highlights errors and puts them in outline.
	lp := writeTestFile(t, dir, "app.log", []byte("2026-12-06T12:00:00Z INFO started\n2026-12-06T12:00:01Z ERROR disk full\n"))
	ldoc, err := Render(context.Background(), lp, "app.log", Options{Width: 80})
	if err != nil || ldoc.Kind != "Log" || len(ldoc.Outline) != 1 || !strings.Contains(ldoc.Meta, "1 errors") {
		t.Fatalf("Log render: err=%v kind=%q meta=%q outline=%+v", err, ldoc.Kind, ldoc.Meta, ldoc.Outline)
	}
}

func TestRenderImageArchiveBinaryCustomRule(t *testing.T) {
	dir := t.TempDir()

	// PNG half-block rendering.
	imgPath := filepath.Join(dir, "sample.png")
	im := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			im.Set(x, y, color.RGBA{R: 195, G: 155, B: 255, A: 255})
		}
	}
	f, _ := os.Create(imgPath)
	png.Encode(f, im)
	f.Close()

	idoc, err := Render(context.Background(), imgPath, "sample.png", Options{Width: 80, Height: 24})
	if err != nil || idoc.Kind != "PNG" || !strings.Contains(idoc.Meta, "8×8") {
		t.Fatalf("PNG render: err=%v kind=%q meta=%q", err, idoc.Kind, idoc.Meta)
	}
	hasBlocks := false
	for _, l := range idoc.Lines {
		if strings.Contains(l.Rendered, "▀") {
			hasBlocks = true
			break
		}
	}
	if !hasBlocks {
		t.Error("PNG render did not emit half-block pixels")
	}

	// ZIP archive listing.
	zp := filepath.Join(dir, "bundle.zip")
	zf, _ := os.Create(zp)
	zw := zip.NewWriter(zf)
	w, _ := zw.Create("hello/world.txt")
	w.Write([]byte("hi"))
	zw.Close()
	zf.Close()

	zdoc, err := Render(context.Background(), zp, "bundle.zip", Options{Width: 80})
	if err != nil || zdoc.Kind != "ZIP" || !strings.Contains(zdoc.RangeText(0, zdoc.Len()-1), "hello/world.txt") {
		t.Fatalf("ZIP render: err=%v kind=%q", err, zdoc.Kind)
	}

	// Binary metadata + hex dump.
	bp := writeTestFile(t, dir, "blob.bin", []byte{0x00, 0x01, 0x02, 0x7f, 'h', 'o', 'p'})
	bdoc, err := Render(context.Background(), bp, "blob.bin", Options{Width: 80})
	if err != nil || bdoc.Kind != "Binary" || !strings.Contains(bdoc.RangeText(0, bdoc.Len()-1), "00000000") {
		t.Fatalf("Binary render: err=%v kind=%q", err, bdoc.Kind)
	}

	// Custom [[preview]] rule.
	cp := writeTestFile(t, dir, "data.custom", []byte("ignored"))
	cdoc, err := Render(context.Background(), cp, "data.custom", Options{
		Width: 80,
		Rules: []Rule{{Match: "*.custom", Run: "echo CUSTOM_OK"}},
	})
	if err != nil || cdoc.Kind != "Custom" || !strings.Contains(cdoc.RangeText(0, cdoc.Len()-1), "CUSTOM_OK") {
		t.Fatalf("Custom rule: err=%v kind=%q", err, cdoc.Kind)
	}
}
