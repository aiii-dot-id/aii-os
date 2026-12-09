package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type grepQuery struct {
	re      *regexp.Regexp
	literal bool
	include string
	context int
	output  string
	offset  int
	limit   int
}

const (
	maxGrepContext = 100
	maxGrepLine    = 500
)

func grepQueryOf(args map[string]any) (grepQuery, error) {
	var q grepQuery
	var err error
	pattern, _ := args["pattern"].(string)
	if q.literal, err = boolArg(args, "literal"); err != nil {
		return q, err
	}
	ignoreCase, err := boolArg(args, "ignore_case")
	if err != nil {
		return q, err
	}
	expr := pattern
	if q.literal {
		expr = regexp.QuoteMeta(pattern)
	}
	if ignoreCase {
		expr = "(?i)" + expr
	}
	if q.re, err = regexp.Compile(expr); err != nil {

		var se *syntax.Error
		if errors.As(err, &se) {
			return q, fmt.Errorf("invalid pattern: %s", se.Code)
		}
		return q, errors.New("invalid pattern")
	}
	if q.include, err = stringArg(args, "include"); err != nil {
		return q, err
	}
	if q.include != "" {
		if err := globError("include", q.include); err != nil {
			return q, err
		}
	}
	if q.context, err = intArg(args, "context", 0); err != nil {
		return q, fmt.Errorf("context: %w", err)
	}
	if q.context < 0 || q.context > maxGrepContext {
		return q, fmt.Errorf("context must be between 0 and %d lines, got %d", maxGrepContext, q.context)
	}
	if q.output, err = stringArg(args, "output"); err != nil {
		return q, err
	}
	switch q.output {
	case "":
		q.output = "content"
	case "content", "files", "count":
	default:
		return q, errors.New("output must be content, files or count")
	}
	q.offset, q.limit, err = pageArgs(args)
	return q, err
}

type walkCoverage struct {
	skipped   int
	excluded  int
	binary    int
	denied    int
	cancelled bool
	cut       int
	depth     int
}

type grepScan struct {
	walkCoverage
	partial  bool
	matches  int
	files    int
	included int
	page     grepPage
}

type grepPage struct {
	out      strings.Builder
	shown    int
	full     bool
	clipped  bool
	lastPath string
	lastLine int
}

type grepLine struct {
	num     int
	text    string
	clipped bool
}

func grepWalk(ctx context.Context, q grepQuery, root string, deny func(string) bool,
	held func(context.Context, string, os.FileInfo, *os.File) error,
	walkDir func(context.Context, *os.File, os.FileInfo) error,
	window func(at, path string),
) (grepScan, error) {
	var s grepScan
	if window != nil {
		window("root", root)
	}
	rootF, rootSt, err := openRoot(root)
	if err != nil {
		s.skipped++
		return s, nil
	}
	if held != nil {
		if kept := held(ctx, root, rootSt, rootF); kept != nil {
			_ = rootF.Close()
			return s, kept
		}
	}
	if !rootSt.IsDir() {
		defer rootF.Close()
		if q.include != "" {
			if !globMatch(q.include, walkRel(root, root)) {
				return s, nil
			}
			s.included++
		}
		if deny != nil && deny(root) {
			s.denied++
			return s, nil
		}
		s.scanOpened(q, root, rootF)
		return s, nil
	}
	s.walkOpenedDir(ctx, q, root, root, rootF, rootSt, deny, held, walkDir, window)
	return s, nil
}

func (s *grepScan) walkOpenedDir(ctx context.Context, q grepQuery, root, dirPath string, dirF *os.File, dirSt os.FileInfo,
	deny func(string) bool,
	held func(context.Context, string, os.FileInfo, *os.File) error,
	walkDir func(context.Context, *os.File, os.FileInfo) error,
	window func(at, path string),
) {
	entries, err := dirF.ReadDir(-1)
	_ = dirF.Close()
	if err != nil {
		s.skipped++
		return
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, d := range entries {
		select {
		case <-ctx.Done():

			s.cancelled = true
			return
		default:
		}
		path := filepath.Join(dirPath, d.Name())
		if d.IsDir() {
			if skipTree(path, root, d) {

				s.excluded++
				continue
			}
			if window != nil {
				window("dir", path)
			}
			subF, subSt, err := openDirNoFollow(path)
			if err != nil {
				s.skipped++
				continue
			}
			if walkDir != nil {
				if err := walkDir(ctx, subF, dirSt); err != nil {
					_ = subF.Close()
					s.denied++
					continue
				}
			}
			s.walkOpenedDir(ctx, q, root, path, subF, subSt, deny, held, walkDir, window)
			if s.cancelled {
				return
			}
			continue
		}
		if !d.Type().IsRegular() {
			continue
		}
		if q.include != "" {
			if !globMatch(q.include, walkRel(root, path)) {
				continue
			}
			s.included++
		}
		if deny != nil && deny(path) {

			s.denied++
			continue
		}
		if window != nil {
			window("file", path)
		}
		s.file(ctx, q, path, held)
	}
}

func skipTree(path, root string, d fs.DirEntry) bool {
	name := d.Name()
	return path != root && (name == ".git" || name == "node_modules")
}

func walkRel(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return filepath.Base(path)
	}
	return rel
}

func (s *grepScan) file(ctx context.Context, q grepQuery, path string,
	held func(context.Context, string, os.FileInfo, *os.File) error,
) {
	f, st, err := openRegular(path)
	if err != nil {
		s.skipped++
		return
	}
	defer f.Close()
	if held != nil {
		if kept := held(ctx, path, st, f); kept != nil {
			s.denied++
			return
		}
	}
	s.scanOpened(q, path, f)
}

func (s *grepScan) scanOpened(q grepQuery, path string, f *os.File) {

	probe := make([]byte, 1024)
	n, _ := f.Read(probe)
	if bytes.IndexByte(probe[:n], 0) >= 0 {

		s.binary++
		return
	}
	if _, err := f.Seek(0, 0); err != nil {
		s.skipped++
		return
	}

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var held []grepLine
	num, found, after := 0, 0, 0
	content := q.output == "content"
	for scanner.Scan() {
		num++
		line := scanner.Bytes()
		if q.re.Match(line) {
			k := s.matches
			s.matches++
			found++
			if q.output == "files" {
				break
			}
			if content && s.page.wants(q, k) {
				s.page.match(q, path, num, line, held)
				after = q.context
			} else if k >= q.offset+q.limit {
				after = 0
			}
		} else if after > 0 {
			s.page.context(path, num, line)
			after--
		}
		if q.context > 0 && content && !s.page.full && s.matches < q.offset+q.limit {
			text, clipped := shownLine(line, nil, num)
			if held = append(held, grepLine{num, text, clipped}); len(held) > q.context {
				held = held[1:]
			}
		}
	}

	if scanner.Err() != nil {
		s.partial = true
	}
	if found == 0 {
		return
	}
	k := s.files
	s.files++
	if !content && s.page.wants(q, k) {
		entry := path
		if q.output == "count" {
			entry += ":" + strconv.Itoa(found)
		}
		if s.page.add(entry + "\n") {
			s.page.shown++
		}
	}
}

func (p *grepPage) wants(q grepQuery, k int) bool {
	return !p.full && k >= q.offset && k < q.offset+q.limit
}

func (p *grepPage) add(line string) bool {
	if p.out.Len()+len(line) > pageBytes {
		p.full = true
		return false
	}
	p.out.WriteString(line)
	return true
}

func (p *grepPage) match(q grepQuery, path string, num int, line []byte, held []grepLine) {
	group := make([]grepLine, 0, len(held)+1)
	for _, h := range held {
		if path != p.lastPath || h.num > p.lastLine {
			group = append(group, h)
		}
	}
	text, clipped := shownLine(line, q.re, num)
	group = append(group, grepLine{num, text, clipped})
	render := func() string {
		var b strings.Builder
		if q.context > 0 && p.out.Len() > 0 && (path != p.lastPath || group[0].num > p.lastLine+1) {
			b.WriteString("--\n")
		}
		for i, g := range group {
			sep := "-"
			if i == len(group)-1 {
				sep = ":"
			}
			fmt.Fprintf(&b, "%s%s%d%s%s\n", path, sep, g.num, sep, g.text)
		}
		return b.String()
	}
	out := render()
	for p.out.Len()+len(out) > pageBytes {
		if p.shown > 0 {
			p.full = true
			return
		}
		if len(group) == 1 {
			break
		}
		group = group[1:]
		out = render()
	}
	p.out.WriteString(out)
	for _, g := range group {
		p.clipped = p.clipped || g.clipped
	}
	p.shown++
	p.lastPath, p.lastLine = path, num
}

func (p *grepPage) context(path string, num int, line []byte) {
	if p.full {
		return
	}
	text, clipped := shownLine(line, nil, num)
	if p.add(fmt.Sprintf("%s-%d-%s\n", path, num, text)) {
		p.clipped = p.clipped || clipped
		p.lastPath, p.lastLine = path, num
	}
}

func shownLine(line []byte, re *regexp.Regexp, num int) (string, bool) {
	if len(line) <= maxGrepLine {
		return string(line), false
	}
	start := 0
	if re != nil {
		if loc := re.FindIndex(line); loc != nil {
			start = max(0, min(loc[0]-maxGrepLine/5, len(line)-maxGrepLine))
		}
	}
	for start > 0 && !utf8.RuneStart(line[start]) {
		start--
	}
	end := min(start+maxGrepLine, len(line))
	for end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	text := string(line[start:end])
	if start > 0 {
		text = "…" + text
	}
	return text + fmt.Sprintf("…[clipped: line %d is %d bytes; read offset=%d shows it]", num, len(line), num), true
}

func dialectHint(pattern string) string {
	for _, bre := range []string{`\|`, `\(`, `\)`, `\{`, `\}`, `\+`, `\?`} {
		if strings.Contains(pattern, bre) {
			return "\n[this engine is Go RE2, not grep(1) BRE: " + bre +
				" matches a literal " + strings.TrimPrefix(bre, `\`) +
				" here. Alternation is a|b, grouping is (a), one-or-more is a+ — all unescaped.]"
		}
	}
	return ""
}

func (t *GrepTool) Execute(ctx context.Context, args map[string]any) (Result, error) {
	pattern, _ := args["pattern"].(string)
	path, _ := args["path"].(string)
	if pattern == "" {
		return Refusal(ReasonArgumentsRequired, "pattern is required"), nil
	}
	q, err := grepQueryOf(args)
	if err != nil {
		return Result{Error: err.Error()}, nil
	}
	var deny func(string) bool
	if t.deny != nil {
		deny = func(p string) bool { return t.deny(ctx, p) }
	}
	scan, rootKept := grepWalk(ctx, q, path, deny, t.held, t.walkDir, t.window)
	if rootKept != nil {
		return Refusal(ReasonPathRefused, "access denied: "+rootKept.Error()), nil
	}
	trouble := scan.partial || scan.cancelled || scan.skipped > 0
	if scan.matches == 0 {

		out := "no matches for the pattern under the path"
		if q.include != "" {

			out += " in " + counted(scan.included, "file", "files") + " matching the include filter"
		}
		if n := scan.skipped; n > 0 {
			out += fmt.Sprintf(" (%d path(s) could not be read)", n)
		}
		if scan.partial {
			out += " (a file could not be scanned to the end)"
		}
		hint := ""
		if !q.literal {
			hint = dialectHint(pattern)
		}
		text := out + coverageNote(scan.walkCoverage, "searched") + hint
		return Result{Output: text, Trailer: text, Truncated: trouble}, nil
	}

	count := scan.matches
	total := counted(scan.matches, "match", "matches") + " in " + counted(scan.files, "file", "files")
	if q.output != "content" {
		count, total = scan.files, counted(scan.files, "file", "files")+" with matches"
		if q.output == "count" {
			total += " (" + counted(scan.matches, "match", "matches") + ")"
		}
	}
	out := scan.page.out.String()
	bodyLen := len(out)
	var trailer strings.Builder
	trailer.WriteString(pageNote(q.offset, scan.page.shown, count, total, scan.cancelled, scan.page.full))
	if scan.skipped > 0 {
		fmt.Fprintf(&trailer, "…[%d path(s) could not be read]\n", scan.skipped)
	}
	if scan.partial {
		trailer.WriteString("…[a file could not be scanned to the end]\n")
	}
	if scan.cancelled {
		trailer.WriteString("…[the search was cancelled before the tree was fully walked]\n")
	}
	trailer.WriteString(coverageNote(scan.walkCoverage, "searched"))
	tStr := trailer.String()
	out += tStr
	if bodyLen > 0 && len(tStr) > 0 && out[bodyLen-1] == '\n' {
		tStr = out[bodyLen-1:]
	}

	more := q.offset+scan.page.shown < count
	return Result{Output: out, Trailer: tStr,
		Truncated: more || scan.page.full || scan.page.clipped || trouble}, nil
}

func coverageNote(c walkCoverage, verb string) string {
	var why []string
	if c.cancelled {
		why = append(why, "the walk was cancelled before the tree was fully walked")
	}
	if c.excluded > 0 {
		why = append(why, fmt.Sprintf("%d directory tree(s) skipped by policy (.git, node_modules)", c.excluded))
	}
	if c.binary > 0 {
		why = append(why, fmt.Sprintf("%d binary file(s) not %s", c.binary, verb))
	}
	if c.skipped > 0 {
		why = append(why, fmt.Sprintf("%d path(s) could not be read", c.skipped))
	}
	if c.denied > 0 {
		why = append(why, fmt.Sprintf("%d path(s) kept by the host (on the substrate floor, or among the places the shell's wall keeps) were not %s", c.denied, verb))
	}
	if c.cut > 0 {
		why = append(why, fmt.Sprintf("%d directory(ies) at depth %d not entered; a larger depth lists what they hold", c.cut, c.depth))
	}
	if len(why) == 0 {
		return ""
	}
	return "\n[coverage: " + strings.Join(why, "; ") + "]"
}
