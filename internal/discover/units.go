package discover

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/liliumapps/hop/internal/place"
)

// detector finds unit directories (relative patterns or paths) in a repo.
type detector struct {
	name string
	find func(repo string) []string
}

var detectors = []detector{
	{"go.work", goWork},
	{"npm", npmWorkspaces},
	{"pnpm", pnpmWorkspaces},
	{"cargo", cargoWorkspace},
	{"gradle", gradleSettings},
}

// Units returns the monorepo units declared in repo. Detectors only parse
// files; they never run build tools.
func Units(repo string) []place.Place {
	seen := map[string]bool{repo: true}
	var out []place.Place
	for _, d := range detectors {
		for _, pat := range d.find(repo) {
			for _, dir := range expand(repo, pat) {
				if seen[dir] {
					continue
				}
				seen[dir] = true
				rel, _ := filepath.Rel(repo, dir)
				out = append(out, place.Place{
					Path:     dir,
					Name:     filepath.Base(repo) + "/" + filepath.ToSlash(rel),
					Kind:     place.Unit,
					Parent:   repo,
					Detector: d.name,
				})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// expand resolves a relative pattern inside repo to existing directories.
// "**" is treated as a single level; negated patterns are skipped.
func expand(repo, pat string) []string {
	pat = strings.TrimSpace(strings.Trim(strings.TrimSpace(pat), `"'`))
	if pat == "" || strings.HasPrefix(pat, "!") || filepath.IsAbs(pat) {
		return nil
	}
	pat = strings.ReplaceAll(pat, "**", "*")
	full := filepath.Join(repo, filepath.FromSlash(pat))
	if !place.Within(full, repo) {
		return nil
	}
	matches, _ := filepath.Glob(full)
	var out []string
	for _, m := range matches {
		if fi, err := os.Stat(m); err == nil && fi.IsDir() && !strings.Contains(m, "node_modules") {
			out = append(out, filepath.Clean(m))
		}
	}
	return out
}

func readFile(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// goWork reads `use` directives, single-line and block form.
func goWork(repo string) []string {
	src := readFile(filepath.Join(repo, "go.work"))
	var out []string
	inBlock := false
	sc := bufio.NewScanner(strings.NewReader(src))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		switch {
		case inBlock && line == ")":
			inBlock = false
		case inBlock && line != "":
			out = append(out, line)
		case line == "use (":
			inBlock = true
		case strings.HasPrefix(line, "use "):
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "use ")))
		}
	}
	return out
}

// npmWorkspaces reads package.json "workspaces" (array or {packages: [...]}).
func npmWorkspaces(repo string) []string {
	src := readFile(filepath.Join(repo, "package.json"))
	if src == "" {
		return nil
	}
	var pkg struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if json.Unmarshal([]byte(src), &pkg) != nil || len(pkg.Workspaces) == 0 {
		return nil
	}
	var list []string
	if json.Unmarshal(pkg.Workspaces, &list) == nil {
		return list
	}
	var obj struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(pkg.Workspaces, &obj) == nil {
		return obj.Packages
	}
	return nil
}

// pnpmWorkspaces reads the `packages:` list of pnpm-workspace.yaml.
func pnpmWorkspaces(repo string) []string {
	src := readFile(filepath.Join(repo, "pnpm-workspace.yaml"))
	var out []string
	in := false
	sc := bufio.NewScanner(strings.NewReader(src))
	for sc.Scan() {
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(raw, " ") && !strings.HasPrefix(raw, "-") {
			in = strings.HasPrefix(line, "packages:")
			continue
		}
		if in && strings.HasPrefix(line, "-") {
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "-")))
		}
	}
	return out
}

// cargoWorkspace reads [workspace] members of Cargo.toml.
func cargoWorkspace(repo string) []string {
	src := readFile(filepath.Join(repo, "Cargo.toml"))
	if src == "" {
		return nil
	}
	var c struct {
		Workspace struct {
			Members []string `toml:"members"`
		} `toml:"workspace"`
	}
	if _, err := toml.Decode(src, &c); err != nil {
		return nil
	}
	return c.Workspace.Members
}

var (
	gradleInclude = regexp.MustCompile(`(?m)^\s*include\s*\(?([^)\n]*)\)?`)
	gradleString  = regexp.MustCompile(`["']([^"']+)["']`)
)

// gradleSettings reads include(...) project paths of settings.gradle(.kts).
func gradleSettings(repo string) []string {
	src := readFile(filepath.Join(repo, "settings.gradle.kts"))
	if src == "" {
		src = readFile(filepath.Join(repo, "settings.gradle"))
	}
	var out []string
	for _, m := range gradleInclude.FindAllStringSubmatch(src, -1) {
		for _, s := range gradleString.FindAllStringSubmatch(m[1], -1) {
			p := strings.TrimPrefix(s[1], ":")
			out = append(out, strings.ReplaceAll(p, ":", "/"))
		}
	}
	return out
}
