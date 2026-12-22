package preview

import (
	"regexp"
	"strings"
)

var (
	mdImage = regexp.MustCompile(`!\[[^\]]*\](\([^)]*\)|\[[^\]]*\])`)
	mdLink  = regexp.MustCompile(`\[([^\]]*)\](\([^)]*\)|\[[^\]]*\])`)
	mdTag   = regexp.MustCompile(`<[^<>]+>`)
	mdMarks = strings.NewReplacer("**", "", "__", "", "`", "")
	mdOther = regexp.MustCompile(`^(#|\||>|[-*+] |\d+\. |\.\. |\[[^\]]+\]:|={3,}$|-{3,}$|~{3,}$|\*{3,}$)`)
)

// Lead is a README's first paragraph of prose as plain text: no title, badges,
// images, lists, or code. It is "" when there is none.
func Lead(readme string) string {
	var para []string
	fence := ""
	lines := strings.Split(strings.ReplaceAll(readme, "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[0] == "---" { // front matter
		for i := 1; i < len(lines); i++ {
			if lines[i] == "---" {
				lines = lines[i+1:]
				break
			}
		}
	}
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		title := i+1 < len(lines) && isUnderline(lines[i+1]) // "Title" over "====="
		code := strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")
		text := ""
		if !code && !title && !mdOther.MatchString(t) {
			text = mdTag.ReplaceAllString(mdImage.ReplaceAllString(t, ""), "")
			text = strings.TrimSpace(mdMarks.Replace(mdLink.ReplaceAllString(text, "$1")))
		}
		if code {
			fence = t[:3]
		}
		if text == "" {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, text)
	}
	return strings.Join(para, " ")
}

func isUnderline(l string) bool {
	l = strings.TrimSpace(l)
	return len(l) >= 3 && (strings.Trim(l, "=") == "" || strings.Trim(l, "-") == "")
}
