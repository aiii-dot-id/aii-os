package tools

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

type LsTool struct {
	deny func(ctx context.Context, path string) bool

	held func(ctx context.Context, path string, file os.FileInfo, by *os.File) error

	walkDir func(ctx context.Context, by *os.File, parent os.FileInfo) error

	window func(at, path string)
}

func (t *LsTool) Name() string { return "ls" }
func (t *LsTool) Description() string {
	return "List a directory: type, modified time (UTC), size, name. recursive skips .git and node_modules."
}

func (t *LsTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"path":      map[string]any{"type": "string", "description": "Directory or file (default: your home)"},
			"recursive": map[string]any{"type": "boolean"},
			"pattern":   map[string]any{"type": "string", "description": "Glob on names: *.go"},
			"depth":     map[string]any{"type": "integer", "description": lsDepthWords},
			"sort":      map[string]any{"type": "string", "enum": []string{"name", "mtime"}, "description": "mtime: newest first"},
			"limit":     map[string]any{"type": "integer"},
			"offset":    map[string]any{"type": "integer"},
		},
	}
}

const lsDepthWords = "Maximum listed levels; a positive depth lists recursively. With recursive=true, zero means no depth bound."

type lsQuery struct {
	recursive bool
	pattern   string
	depth     int
	byTime    bool
	offset    int
	limit     int
}

func lsQueryOf(args map[string]any) (lsQuery, error) {
	var q lsQuery
	var err error
	if q.recursive, err = boolArg(args, "recursive"); err != nil {
		return q, err
	}
	if q.pattern, err = stringArg(args, "pattern"); err != nil {
		return q, err
	}
	if q.pattern != "" {
		if err := globError("pattern", q.pattern); err != nil {
			return q, err
		}
	}
	if q.depth, err = intArg(args, "depth", 0); err != nil {
		return q, fmt.Errorf("depth: %w", err)
	}

	switch {
	case q.depth < 0:
		return q, fmt.Errorf("depth must not be negative, got %d", q.depth)
	case q.depth > 0:
		q.recursive = true
	case !q.recursive:
		q.depth = 1
	}
	order, err := stringArg(args, "sort")
	if err != nil {
		return q, err
	}
	switch order {
	case "", "name":
	case "mtime":
		q.byTime = true
	default:
		return q, errors.New("sort must be name or mtime")
	}
	q.offset, q.limit, err = pageArgs(args)
	return q, err
}

type lsEntry struct {
	rel    string
	path   string
	target string
	info   fs.FileInfo
	at     int
}

type lsWalk struct {
	walkCoverage
	total int
	kept  []lsEntry
}

func (t *LsTool) Execute(ctx context.Context, args map[string]any) (Result, error) {
	path, _ := args["path"].(string)
	q, err := lsQueryOf(args)
	if err != nil {
		return failed(ReasonArgumentInvalid, err.Error()), nil
	}

	if t.window != nil {
		t.window("root", path)
	}
	rootF, rootSt, err := openRoot(path)
	if err != nil {
		return failedOn(err), nil
	}
	if t.held != nil {
		if kept := t.held(ctx, path, rootSt, rootF); kept != nil {
			_ = rootF.Close()
			return Refusal(ReasonPathRefused, "access denied: "+kept.Error()), nil
		}
	}
	root := path
	if at, aerr := openedAt(rootF); aerr == nil && at != "" {
		root = at
	} else {
		root = firewall.ResolvePath(path)
	}
	l := lsWalk{walkCoverage: walkCoverage{depth: q.depth}}
	var deny func(string) bool
	if t.deny != nil {
		deny = func(p string) bool { return t.deny(ctx, p) }
	}
	if !rootSt.IsDir() {
		_ = rootF.Close()
		rel := walkRel(root, root)
		if deny != nil && deny(root) {
			l.denied++
		} else if q.pattern == "" || globMatch(q.pattern, rel) {
			l.addInfo(q, rel, root, "", rootSt)
		}
	} else {
		l.walkOpenedDir(ctx, q, root, root, rootF, rootSt, deny, t.held, t.walkDir, t.window)
	}
	if q.byTime {
		l.newestFirst()
		l.kept = l.kept[min(q.offset, len(l.kept)):min(q.offset+q.limit, len(l.kept))]
	}
	if l.total == 0 {

		out := "no entries under the path"
		if q.pattern != "" {
			out += " matching the pattern"
		}
		out += coverageNote(l.walkCoverage, "listed")
		return Result{Output: out, Trailer: out, Truncated: l.skipped > 0 || l.cancelled}, nil
	}
	var page strings.Builder
	shown, full := 0, false
	for _, e := range l.kept {
		line := lsLine(e)
		if shown > 0 && page.Len()+len(line) > pageBytes {
			full = true
			break
		}
		page.WriteString(line)
		shown++
	}
	more := q.offset+shown < l.total
	out := page.String()
	bodyLen := len(out)
	tStr := pageNote(q.offset, shown, l.total, counted(l.total, "entry", "entries"), l.cancelled, full) +
		coverageNote(l.walkCoverage, "listed")
	out += tStr
	if bodyLen > 0 && len(tStr) > 0 && out[bodyLen-1] == '\n' {
		tStr = out[bodyLen-1:]
	}
	return Result{Output: out, Trailer: tStr,
		Truncated: more || full || l.skipped > 0 || l.cancelled}, nil
}

func (l *lsWalk) walkOpenedDir(ctx context.Context, q lsQuery, root, dirPath string, dirF *os.File, dirSt os.FileInfo,
	deny func(string) bool,
	held func(context.Context, string, os.FileInfo, *os.File) error,
	walkDir func(context.Context, *os.File, os.FileInfo) error,
	window func(at, path string),
) {
	entries, err := dirF.ReadDir(-1)
	_ = dirF.Close()
	if err != nil {
		l.skipped++
		return
	}
	var ld *listDir
	if held != nil {
		ld, err = openListDir(dirPath, dirSt)
		if err != nil {
			l.skipped++
			return
		}
		defer ld.close()
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	for _, d := range entries {
		select {
		case <-ctx.Done():
			l.cancelled = true
			return
		default:
		}
		path := filepath.Join(dirPath, d.Name())
		rel := walkRel(root, path)
		if deny != nil && deny(path) {

			l.denied++
		} else if q.pattern == "" || globMatch(q.pattern, rel) {
			if window != nil {
				window("entry", path)
			}
			l.add(ctx, q, rel, path, d.Name(), d, ld, held)
		}
		if !d.IsDir() {
			continue
		}
		switch {
		case !q.recursive:
			continue
		case skipTree(path, root, d):
			l.excluded++
			continue
		case q.depth > 0 && strings.Count(filepath.ToSlash(rel), "/")+1 >= q.depth:
			l.cut++
			continue
		}
		if window != nil {
			window("dir", path)
		}
		subF, subSt, err := openDirNoFollow(path)
		if err != nil {
			l.skipped++
			continue
		}
		if walkDir != nil {
			if err := walkDir(ctx, subF, dirSt); err != nil {
				_ = subF.Close()
				l.denied++
				continue
			}
		}
		l.walkOpenedDir(ctx, q, root, path, subF, subSt, deny, held, walkDir, window)
		if l.cancelled {
			return
		}
	}
}

func (l *lsWalk) add(ctx context.Context, q lsQuery, rel, path, name string, d fs.DirEntry,
	ld *listDir,
	held func(context.Context, string, os.FileInfo, *os.File) error,
) {
	if held != nil {
		f, st, target, err := ld.openEntry(path, name)
		if err != nil {
			l.skipped++
			return
		}
		if f != nil {
			defer f.Close()
		}
		if st.Mode().IsRegular() {
			if f == nil || held(ctx, path, st, f) != nil {
				l.denied++
				return
			}
		}
		l.addInfo(q, rel, path, target, st)
		return
	}
	at := l.total
	if !q.byTime && (at < q.offset || at >= q.offset+q.limit) {
		l.total++
		return
	}
	info, err := d.Info()
	if err != nil {
		l.skipped++
		return
	}
	var target string
	if info.Mode()&fs.ModeSymlink != 0 {
		target, _ = os.Readlink(path)
	}
	l.addInfo(q, rel, path, target, info)
}

func (l *lsWalk) addInfo(q lsQuery, rel, path, target string, info fs.FileInfo) {
	at := l.total
	if !q.byTime && (at < q.offset || at >= q.offset+q.limit) {
		l.total++
		return
	}
	l.total++
	l.kept = append(l.kept, lsEntry{rel, path, target, info, at})

	if keep := q.offset + q.limit; q.byTime && len(l.kept) >= 2*keep+64 {
		l.newestFirst()
		l.kept = l.kept[:keep]
	}
}

func (l *lsWalk) newestFirst() {
	sort.Slice(l.kept, func(i, j int) bool {
		a, b := l.kept[i], l.kept[j]
		if !a.info.ModTime().Equal(b.info.ModTime()) {
			return a.info.ModTime().After(b.info.ModTime())
		}
		return a.at < b.at
	})
}

func lsLine(e lsEntry) string {
	mode := e.info.Mode()
	kind, size, name := "o", "-", e.rel
	switch {
	case mode.IsDir():
		kind, name = "d", name+string(filepath.Separator)
	case mode&fs.ModeSymlink != 0:
		kind = "l"
		if e.target != "" {
			name += " -> " + e.target
		}
	case mode.IsRegular():
		kind, size = "f", strconv.FormatInt(e.info.Size(), 10)
	}
	return kind + "  " + e.info.ModTime().UTC().Format(time.RFC3339) + "  " + size + "  " + name + "\n"
}

func (t *LsTool) ReadOnly() bool { return true }
