package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ListFiles returns all non-ignored, existing files in a git repo, respecting
// repository .gitignore files, .git/info/exclude, and global core.excludesFile.
// Paths are slash-separated and relative to dir.
func ListFiles(ctx context.Context, dir string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := run(ctx, dir, []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"})
	if err != nil {
		return nil, err
	}
	deleted := map[string]bool{}
	if del, derr := run(ctx, dir, []string{"ls-files", "-z", "--deleted"}); derr == nil && len(del) > 0 {
		for _, p := range strings.Split(string(del), "\x00") {
			if p != "" {
				deleted[p] = true
			}
		}
	}
	seen := make(map[string]bool)
	var files []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p == "" || deleted[p] || seen[p] {
			continue
		}
		seen[p] = true
		files = append(files, p)
	}
	return files, nil
}

// GrepMatch is one search match inside a file.
type GrepMatch struct {
	Path string // slash-separated, relative to dir
	Line int    // 1-based line number
	Text string // matching line text
}

// GrepOptions control text search across files.
type GrepOptions struct {
	Query         string
	Regex         bool
	CaseSensitive bool
	Include       []string // optional glob filters
	Limit         int
}

// Grep searches text files under dir, respecting .gitignore and skipping
// binary/junk files. Uses ripgrep when installed, falling back to git grep,
// then a built-in walker.
func Grep(ctx context.Context, dir string, isGit bool, opts GrepOptions) ([]GrepMatch, error) {
	query := strings.TrimSpace(opts.Query)
	if query == "" {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if rg, err := exec.LookPath("rg"); err == nil {
		return grepRG(ctx, rg, dir, query, opts.Regex, opts.CaseSensitive, opts.Include, limit)
	}
	if isGit {
		return grepGit(ctx, dir, query, opts.Regex, opts.CaseSensitive, opts.Include, limit)
	}
	return grepWalk(ctx, dir, query, opts.Regex, opts.CaseSensitive, opts.Include, limit)
}

func grepRG(ctx context.Context, rg, dir, query string, regex, caseSens bool, include []string, limit int) ([]GrepMatch, error) {
	args := []string{
		"--vimgrep", "--no-heading", "--color=never",
		"--max-filesize=1M", "--max-columns=300", "--max-columns-preview",
		"--glob", "!.git/",
		"--glob", "!node_modules/",
		"--glob", "!dist/",
		"--glob", "!build/",
		"--glob", "!target/",
		"--glob", "!vendor/",
		"--glob", "!*.min.js",
		"--glob", "!*.min.css",
	}
	if caseSens {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--smart-case")
	}
	if !regex {
		args = append(args, "--fixed-strings")
	}
	for _, inc := range include {
		if strings.TrimSpace(inc) != "" {
			args = append(args, "--glob", inc)
		}
	}
	args = append(args, "--", query, ".")
	cmd := exec.CommandContext(ctx, rg, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		// Exit code 1 means no matches in ripgrep.
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return nil, nil
		}
		if out.Len() == 0 {
			if msg := strings.TrimSpace(errb.String()); msg != "" {
				return nil, errors.New(firstLine(msg))
			}
			return nil, err
		}
	}
	return parseColonMatches(out.Bytes(), limit, true), nil
}

func grepGit(ctx context.Context, dir, query string, regex, caseSens bool, include []string, limit int) ([]GrepMatch, error) {
	// New files count too, as they do for ripgrep; ignored ones still don't.
	args := []string{"grep", "--untracked", "-n", "-I", "--no-color"}
	if regex {
		args = append(args, "-E")
	} else {
		args = append(args, "-F")
	}
	if !caseSens && query == strings.ToLower(query) {
		args = append(args, "-i")
	}
	args = append(args, "-e", query)
	if len(include) > 0 {
		var specs []string
		for _, inc := range include {
			if spec := gitPathspec(inc); spec != "" {
				specs = append(specs, spec)
			}
		}
		if len(specs) > 0 {
			args = append(args, "--")
			args = append(args, specs...)
		}
	}
	out, err := run(ctx, dir, args, 1)
	if err != nil {
		return nil, err
	}
	return parseColonMatches(out, limit, false), nil
}

func parseColonMatches(data []byte, limit int, hasCol bool) []GrepMatch {
	var out []GrepMatch
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 512*1024)
	for sc.Scan() && len(out) < limit {
		line := sc.Text()
		parts := 3
		if hasCol {
			parts = 4
		}
		f := strings.SplitN(line, ":", parts)
		if len(f) < parts {
			continue
		}
		n, err := strconv.Atoi(f[1])
		if err != nil || n < 1 {
			continue
		}
		p := strings.TrimPrefix(filepath.ToSlash(f[0]), "./")
		text := f[parts-1]
		out = append(out, GrepMatch{Path: p, Line: n, Text: strings.TrimSpace(text)})
	}
	return out
}

func grepWalk(ctx context.Context, dir, query string, regex, caseSens bool, include []string, limit int) ([]GrepMatch, error) {
	var re *regexp.Regexp
	smartLower := !caseSens && query == strings.ToLower(query)
	if regex {
		pat := query
		if smartLower {
			pat = "(?i)" + pat
		}
		var err error
		re, err = regexp.Compile(pat)
		if err != nil {
			return nil, err
		}
	}
	needle := query
	if smartLower {
		needle = strings.ToLower(query)
	}
	skipDirs := map[string]bool{
		".git": true, "node_modules": true, "dist": true, "build": true,
		"target": true, "vendor": true, "__pycache__": true, ".venv": true,
		".next": true, ".cache": true,
	}
	var out []GrepMatch
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil || len(out) >= limit {
			if len(out) >= limit || ctx.Err() != nil {
				return fs.SkipAll
			}
			return nil
		}
		if d.IsDir() {
			if p != dir && skipDirs[d.Name()] {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if len(include) > 0 && !matchAnyInclude(include, rel) {
			return nil
		}
		fi, err := d.Info()
		if err != nil || fi.Size() == 0 || fi.Size() > 1<<20 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(data[:min(len(data), 4096)], 0) >= 0 {
			return nil
		}
		sc := bufio.NewScanner(bytes.NewReader(data))
		for ln := 1; sc.Scan() && len(out) < limit; ln++ {
			txt := sc.Text()
			matched := false
			if re != nil {
				matched = re.MatchString(txt)
			} else {
				hay := txt
				if smartLower {
					hay = strings.ToLower(txt)
				}
				matched = strings.Contains(hay, needle)
			}
			if matched {
				out = append(out, GrepMatch{Path: rel, Line: ln, Text: strings.TrimSpace(txt)})
			}
		}
		return nil
	})
	return out, nil
}

func gitPathspec(inc string) string {
	inc = strings.TrimSpace(inc)
	if inc == "" {
		return ""
	}
	inc, exclude := strings.CutPrefix(inc, "!")
	if inc == "" {
		return ""
	}
	if !strings.Contains(inc, "/") {
		inc = "**/" + inc
	}
	if exclude {
		return ":(glob,exclude)" + inc
	}
	return ":(glob)" + inc
}

func matchAnyInclude(pats []string, rel string) bool {
	base := path.Base(rel)
	hasPos, posMatch := false, false
	for _, pat := range pats {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		clean, exclude := strings.CutPrefix(pat, "!")
		clean = strings.TrimPrefix(clean, "**/")
		if clean == "" {
			continue
		}
		okBase, _ := path.Match(clean, base)
		okRel, _ := path.Match(clean, rel)
		hit := okBase || okRel
		if exclude {
			if hit {
				return false
			}
			continue
		}
		hasPos = true
		if hit {
			posMatch = true
		}
	}
	return !hasPos || posMatch
}

// RepoError pairs one repo path with the error from searching it.
type RepoError struct {
	Repo string
	Err  error
}

// GrepRepos searches each repo under root in parallel (each with its own
// .gitignore) and merges the matches with paths relative to root. Every repo
// gets a fair share of the limit so one busy repo cannot hide the others.
func GrepRepos(ctx context.Context, root string, repos []string, opts GrepOptions) ([]GrepMatch, error) {
	out, repoErrs := GrepReposPartial(ctx, root, repos, opts)
	if len(out) == 0 && len(repoErrs) > 0 {
		return nil, repoErrs[0].Err
	}
	return out, nil
}

// GrepReposPartial is GrepRepos returning both matches from succeeding repos
// and per-repo errors for any repos that could not be searched.
func GrepReposPartial(ctx context.Context, root string, repos []string, opts GrepOptions) ([]GrepMatch, []RepoError) {
	if strings.TrimSpace(opts.Query) == "" || len(repos) == 0 {
		return nil, nil
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 200
	}
	per := opts
	per.Limit = max(25, limit/len(repos))
	results := make([][]GrepMatch, len(repos))
	errs := make([]error, len(repos))
	sem := make(chan struct{}, 8)
	done := make(chan struct{})
	for i, r := range repos {
		go func(i int, r string) {
			defer func() { done <- struct{}{} }()
			sem <- struct{}{}
			defer func() { <-sem }()
			ms, err := Grep(ctx, r, true, per)
			prefix, rerr := filepath.Rel(root, r)
			if rerr != nil {
				prefix = filepath.Base(r)
			}
			prefix = filepath.ToSlash(prefix)
			for j := range ms {
				ms[j].Path = path.Join(prefix, ms[j].Path)
			}
			results[i], errs[i] = ms, err
		}(i, r)
	}
	for range repos {
		<-done
	}
	var out []GrepMatch
	var repoErrs []RepoError
	for i, r := range repos {
		out = append(out, results[i]...)
		if errs[i] != nil {
			repoErrs = append(repoErrs, RepoError{Repo: r, Err: errs[i]})
		}
	}
	return out, repoErrs
}
