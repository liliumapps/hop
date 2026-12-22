package preview

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/theme"
)

func isImageExt(ext string) bool {
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif":
		return true
	}
	return false
}

func isArchiveName(base string) bool {
	return strings.HasSuffix(base, ".zip") ||
		strings.HasSuffix(base, ".tar") ||
		strings.HasSuffix(base, ".tar.gz") ||
		strings.HasSuffix(base, ".tgz")
}

// renderImage decodes PNG/JPEG/GIF and draws a crisp 24-bit truecolor Unicode
// half-block (▀) preview scaled to fit the pane without interfering with overlays.
func renderImage(absPath, relPath string, fi os.FileInfo, opts Options) (*Document, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	img, format, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, fmt.Errorf("empty image")
	}

	maxCols := max(16, min(opts.Width-4, 120))
	maxRows := max(8, min(opts.Height-5, 44))
	maxPixH := maxRows * 2 // 2 vertical pixels per terminal row using '▀'

	// Compute scaled pixel dimensions preserving aspect ratio.
	dstW := srcW
	dstH := srcH
	if dstW > maxCols {
		dstH = max(2, dstH*maxCols/dstW)
		dstW = maxCols
	}
	if dstH > maxPixH {
		dstW = max(1, dstW*maxPixH/dstH)
		dstH = maxPixH
	}
	if dstH%2 != 0 {
		dstH++
	}

	var lines []Line
	info := fmt.Sprintf("%s · %d×%d · %s", strings.ToUpper(format), srcW, srcH, FormatSize(fi.Size()))
	lines = append(lines,
		Line{Rendered: theme.Fg(theme.P().Accent) + "\x1b[1m" + info + "\x1b[0m", Plain: info},
		Line{},
	)

	for row := 0; row < dstH; row += 2 {
		var sb strings.Builder
		for col := 0; col < dstW; col++ {
			tr, tg, tb := sampleRGB(img, b, col, row, dstW, dstH)
			br, bgc, bb := sampleRGB(img, b, col, row+1, dstW, dstH)
			fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", tr, tg, tb, br, bgc, bb)
		}
		sb.WriteString("\x1b[0m")
		lines = append(lines, Line{Rendered: sb.String(), Plain: ""})
	}

	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         strings.ToUpper(format),
		Meta:         info,
		Lines:        lines,
		Rendered:     true,
		CanToggleRaw: true,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}, nil
}

// sampleRGB area-averages the source rectangle mapped to pixel (col, row),
// compositing alpha cleanly over the theme's background.
func sampleRGB(img image.Image, b image.Rectangle, col, row, dstW, dstH int) (red, green, blue uint8) {
	x0 := b.Min.X + col*b.Dx()/dstW
	x1 := max(x0+1, b.Min.X+(col+1)*b.Dx()/dstW)
	y0 := b.Min.Y + row*b.Dy()/dstH
	y1 := max(y0+1, b.Min.Y+(row+1)*b.Dy()/dstH)
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	// Step smoothly when downscaling huge images so rendering stays <20ms.
	stepX := max(1, (x1-x0)/4)
	stepY := max(1, (y1-y0)/4)

	var sr, sg, sb, count uint64
	var bgR, bgG, bgB uint64 = 24, 22, 34
	if !theme.P().Dark {
		bgR, bgG, bgB = 255, 255, 255
	}
	for y := y0; y < y1; y += stepY {
		for x := x0; x < x1; x += stepX {
			r, g, bl, a := img.At(x, y).RGBA()
			// RGBA() returns premultiplied 16-bit values [0..65535].
			r8, g8, b8, a8 := uint64(r>>8), uint64(g>>8), uint64(bl>>8), uint64(a>>8)
			inv := 255 - a8
			sr += r8 + (bgR*inv)/255
			sg += g8 + (bgG*inv)/255
			sb += b8 + (bgB*inv)/255
			count++
		}
	}
	if count == 0 {
		return uint8(bgR), uint8(bgG), uint8(bgB)
	}
	return uint8(min(255, sr/count)), uint8(min(255, sg/count)), uint8(min(255, sb/count))
}

type archiveEntry struct {
	name string
	size int64
	dir  bool
}

// renderArchive lists entries inside .zip, .tar, .tar.gz, and .tgz archives.
func renderArchive(absPath, relPath string, fi os.FileInfo) (*Document, error) {
	base := strings.ToLower(path.Base(relPath))
	var entries []archiveEntry
	var kind string

	switch {
	case strings.HasSuffix(base, ".zip"):
		kind = "ZIP"
		zr, err := zip.OpenReader(absPath)
		if err != nil {
			return nil, err
		}
		defer func() { _ = zr.Close() }()
		for _, f := range zr.File {
			entries = append(entries, archiveEntry{
				name: f.Name,
				size: int64(f.UncompressedSize64),
				dir:  f.FileInfo().IsDir(),
			})
		}
	case strings.HasSuffix(base, ".tar.gz") || strings.HasSuffix(base, ".tgz") || strings.HasSuffix(base, ".tar"):
		f, err := os.Open(absPath)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		var r io.Reader = f
		if strings.HasSuffix(base, ".tar.gz") || strings.HasSuffix(base, ".tgz") {
			kind = "TAR.GZ"
			gz, err := gzip.NewReader(f)
			if err != nil {
				return nil, err
			}
			defer func() { _ = gz.Close() }()
			r = gz
		} else {
			kind = "TAR"
		}
		tr := tar.NewReader(r)
		for len(entries) < 2000 {
			hdr, err := tr.Next()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			entries = append(entries, archiveEntry{
				name: hdr.Name,
				size: hdr.Size,
				dir:  hdr.Typeflag == tar.TypeDir,
			})
		}
	default:
		return nil, fmt.Errorf("unsupported archive")
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	var totalSize int64
	for _, e := range entries {
		totalSize += e.size
	}

	meta := fmt.Sprintf("%d entries · %s uncompressed · %s on disk", len(entries), FormatSize(totalSize), FormatSize(fi.Size()))
	lines := []Line{
		{Rendered: theme.Fg(theme.P().Accent) + "\x1b[1m" + kind + " Archive\x1b[0m  " + theme.Fg(theme.P().Dim) + meta + "\x1b[0m", Plain: kind + " Archive  " + meta},
		{Rendered: theme.Fg(theme.P().Border) + strings.Repeat("─", 56) + "\x1b[0m", Plain: strings.Repeat("─", 56)},
	}
	for _, e := range entries {
		sz := FormatSize(e.size)
		if e.dir {
			sz = "dir"
		}
		plain := fmt.Sprintf("%9s  %s", sz, e.name)
		var styled string
		if e.dir {
			styled = fmt.Sprintf(theme.Fg(theme.P().Dim)+"%9s\x1b[0m  "+theme.Fg(theme.P().Orange)+"%s\x1b[0m", sz, e.name)
		} else {
			styled = fmt.Sprintf(theme.Fg(theme.P().Cyan)+"%9s\x1b[0m  %s", sz, e.name)
		}
		lines = append(lines, Line{Rendered: styled, Plain: plain})
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         kind,
		Meta:         meta,
		Lines:        lines,
		Rendered:     true,
		CanToggleRaw: true,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}, nil
}

// renderPDF extracts readable text using pdftotext when available.
func renderPDF(ctx context.Context, absPath, relPath string, fi os.FileInfo, _ Options) (*Document, error) {
	tool, err := exec.LookPath("pdftotext")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, "-layout", absPath, "-")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	pages := strings.Split(strings.TrimRight(out.String(), "\f\n"), "\f")
	var lines []Line
	var outline []OutlineItem
	for pi, page := range pages {
		hdr := fmt.Sprintf("── Page %d ─────────────────────────────────────", pi+1)
		outline = append(outline, OutlineItem{Title: fmt.Sprintf("Page %d", pi+1), Row: len(lines)})
		lines = append(lines, Line{Rendered: theme.Fg(theme.P().Accent) + "\x1b[1m" + hdr + "\x1b[0m", Plain: hdr})
		for _, l := range strings.Split(strings.TrimRight(strings.ReplaceAll(page, "\r\n", "\n"), "\n"), "\n") {
			lines = append(lines, Line{Rendered: l, Plain: l})
		}
		lines = append(lines, Line{})
	}
	meta := fmt.Sprintf("%d pages · %s", len(pages), FormatSize(fi.Size()))
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "PDF",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Rendered:     true,
		CanToggleRaw: true,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}, nil
}

// renderSQLite inspects tables, row counts, and sample rows using sqlite3 -readonly.
func renderSQLite(ctx context.Context, absPath, relPath string, fi os.FileInfo, _ Options) (*Document, error) {
	tool, err := exec.LookPath("sqlite3")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	runSQL := func(args ...string) (string, error) {
		all := append([]string{"-readonly", absPath}, args...)
		cmd := exec.CommandContext(ctx, tool, all...)
		var out bytes.Buffer
		cmd.Stdout = &out
		err := cmd.Run()
		return strings.TrimSpace(out.String()), err
	}

	tblOut, err := runSQL("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name;")
	if err != nil {
		return nil, err
	}
	var tables []string
	if tblOut != "" {
		tables = strings.Split(tblOut, "\n")
	}

	meta := fmt.Sprintf("%d tables · %s", len(tables), FormatSize(fi.Size()))
	lines := []Line{
		{Rendered: theme.Fg(theme.P().Accent) + "\x1b[1mSQLite Database\x1b[0m  " + theme.Fg(theme.P().Dim) + meta + "\x1b[0m", Plain: "SQLite Database  " + meta},
		{},
	}
	var outline []OutlineItem
	for _, tbl := range tables {
		qTbl := `"` + strings.ReplaceAll(tbl, `"`, `""`) + `"`
		cnt, _ := runSQL("SELECT COUNT(*) FROM " + qTbl + ";")
		hdr := fmt.Sprintf("▸ %s  (%s rows)", tbl, cnt)
		outline = append(outline, OutlineItem{Title: tbl, Row: len(lines)})
		lines = append(lines, Line{Rendered: "\x1b[1m" + theme.Fg(theme.P().Cyan) + hdr + "\x1b[0m", Plain: hdr})
		sample, err := runSQL("-box", "SELECT * FROM "+qTbl+" LIMIT 15;")
		if err == nil && sample != "" {
			for _, sl := range strings.Split(sample, "\n") {
				lines = append(lines, Line{Rendered: sl, Plain: sl})
			}
		} else {
			lines = append(lines, Line{Rendered: theme.Fg(theme.P().Dim) + "  (empty table)\x1b[0m", Plain: "  (empty table)"})
		}
		lines = append(lines, Line{})
	}
	if len(tables) == 0 {
		lines = append(lines, Line{Rendered: theme.Fg(theme.P().Dim) + "(no tables)\x1b[0m", Plain: "(no tables)"})
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "SQLite",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Rendered:     true,
		CanToggleRaw: true,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}, nil
}

// renderBinary displays a clean metadata card and a hex + ASCII dump instead of garbled bytes.
func renderBinary(absPath, relPath string, fi os.FileInfo, data []byte, fullHex bool) *Document {
	mime := http.DetectContentType(data)
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:8])

	meta := fmt.Sprintf("%s · %s", mime, FormatSize(fi.Size()))
	lines := []Line{
		{Rendered: theme.Fg(theme.P().Accent) + "\x1b[1mBinary File\x1b[0m", Plain: "Binary File"},
		{},
		kvLine("MIME", mime),
		kvLine("Size", fmt.Sprintf("%s (%d bytes)", FormatSize(fi.Size()), fi.Size())),
		kvLine("Mode", fi.Mode().String()),
		kvLine("Modified", fi.ModTime().Format("2006-01-02 15:04:05")),
		kvLine("SHA-256", sha+"… (prefix)"),
		{},
		{Rendered: theme.Fg(theme.P().Accent) + "Hex preview\x1b[0m", Plain: "Hex preview"},
	}

	limit := 512
	if fullHex {
		limit = 4096
	}
	if len(data) < limit {
		limit = len(data)
	}
	for off := 0; off < limit; off += 16 {
		end := min(off+16, limit)
		chunk := data[off:end]
		var hexPart, asciiPart strings.Builder
		for i := 0; i < 16; i++ {
			if i == 8 {
				hexPart.WriteByte(' ')
			}
			if i < len(chunk) {
				fmt.Fprintf(&hexPart, "%02x ", chunk[i])
				b := chunk[i]
				if b >= 0x20 && b <= 0x7e {
					asciiPart.WriteByte(b)
				} else {
					asciiPart.WriteByte('.')
				}
			} else {
				hexPart.WriteString("   ")
				asciiPart.WriteByte(' ')
			}
		}
		plain := fmt.Sprintf("%08x  %s |%s|", off, hexPart.String(), asciiPart.String())
		styled := fmt.Sprintf(theme.Fg(theme.P().Dim)+"%08x\x1b[0m  "+theme.Fg(theme.P().Cyan)+"%s\x1b[0m "+theme.Fg(theme.P().Dim)+"|\x1b[0m%s"+theme.Fg(theme.P().Dim)+"|\x1b[0m", off, hexPart.String(), asciiPart.String())
		lines = append(lines, Line{Rendered: styled, Plain: plain})
	}
	if len(data) > limit {
		note := fmt.Sprintf("… showing first %d bytes (press m for more) …", limit)
		lines = append(lines, Line{Rendered: theme.Fg(theme.P().Dim) + note + "\x1b[0m", Plain: note})
	}

	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "Binary",
		Meta:         meta,
		Lines:        lines,
		Rendered:     !fullHex,
		CanToggleRaw: len(data) > 512,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}
}

func kvLine(k, v string) Line {
	plain := fmt.Sprintf("%-10s %s", k, v)
	styled := fmt.Sprintf(theme.Fg(theme.P().Dim)+"%-10s\x1b[0m %s", k, v)
	return Line{Rendered: styled, Plain: plain}
}
