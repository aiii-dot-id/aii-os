package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type WriteTool struct {
	deny func(ctx context.Context, path string) bool

	kept func(ctx context.Context, path string) error

	keptEntry func(ctx context.Context, path string) error

	held func(ctx context.Context, path string, file os.FileInfo, by *os.File) error

	rename func(oldpath, newpath string) error

	measure func(ctx context.Context, path string) (os.FileInfo, int64, int, error)

	window func(at, path string)
}

func (t *WriteTool) Name() string { return "write" }
func (t *WriteTool) Description() string {
	return "Write, delete, move or copy a file; missing parent directories are made. Copying a directory, or deleting a full one, needs recursive."
}

func (t *WriteTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"file_path": map[string]any{"type": "string"},
			"content":   map[string]any{"type": "string"},
			"action":    map[string]any{"type": "string", "enum": []string{"write", "delete", "move", "copy"}},
			"to":        map[string]any{"type": "string", "description": "Full new path (move, copy)"},
			"recursive": map[string]any{"type": "boolean"},
		},
		"required": []string{"file_path"},
	}
}

func (t *WriteTool) Execute(ctx context.Context, args map[string]any) (Result, error) {
	path, _ := args["file_path"].(string)
	if path == "" {
		return Refusal(ReasonArgumentsRequired, "file_path is required"), nil
	}
	action, err := stringArg(args, "action")
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	recursive, err := boolArg(args, "recursive")
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	to, err := stringArg(args, "to")
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	switch action {
	case "", "write", "delete":
		if to != "" {
			return Refusal(ReasonArgumentsRequired, "to is the destination of a move or a copy; pass action=move or action=copy with it"), nil
		}
	case "move", "copy":
		if to == "" {
			return Refusal(ReasonArgumentsRequired, "malformed arguments: missing required to for "+action), nil
		}
	default:
		return Refusal(ReasonArgumentsRequired, "action must be write, delete, move or copy"), nil
	}

	if err := ctx.Err(); err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	switch action {
	case "delete":
		return t.delete(ctx, path, recursive)
	case "move":
		return t.move(ctx, path, to)
	case "copy":
		return t.copy(ctx, path, to, recursive)
	}

	content, ok := args["content"].(string)
	if !ok {
		return Refusal(ReasonArgumentsRequired, "malformed arguments: missing required content for write"), nil
	}

	if err := ctx.Err(); err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	measure := t.measure
	if measure == nil {
		measure = previousFile
	}
	measured, prevBytes, prevLines, prevErr := measure(ctx, path)
	if errors.Is(prevErr, errReceiptNotRegular) {
		return Result{Error: prevErr.Error()}, nil
	}
	if err := ctx.Err(); err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}

	parents, err := makeParents(path)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	if t.window != nil {
		t.window("parents", path)
	}
	same, made, err := writeFileNoFollowSame(path, []byte(content), 0644, measured, t.heldIn(ctx))
	if heldKept(err) {
		var undo error
		if stillMade(path, made) {
			undo = os.Remove(path)
		}
		return refuseMade("", err, "file_path", errors.Join(undo, unmake(parents))), nil
	}

	if kept := t.madeKept(ctx, path, made != nil, parents); kept != nil {
		var undo error
		if stillMade(path, made) {
			undo = os.Remove(path)
		}
		return refuseMade("", kept, "file_path", errors.Join(undo, unmake(parents))), nil
	}
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	switch {
	case made != nil:

		prevErr = fs.ErrNotExist
	case !same && (measured != nil || prevErr == nil || errors.Is(prevErr, fs.ErrNotExist)):

		prevErr = errReceiptMoved
	}

	return Result{Output: fmt.Sprintf("Wrote %d bytes to file_path %s", len(content),
		replacedNote(prevBytes, prevLines, prevErr, same, content)) + created(parents)}, nil
}

const writeReceiptMaxBytes int64 = 1 << 20

var errReceiptNotRegular = errors.New("write receipt requires a regular file")

var errReceiptMoved = errors.New("the file at this path changed between measuring it and writing; counts unavailable")

func previousFile(ctx context.Context, path string) (os.FileInfo, int64, int, error) {
	f, err := openWriteReceipt(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, 0, err
	}
	if !st.Mode().IsRegular() {
		return nil, 0, 0, errReceiptNotRegular
	}
	if st.Size() > writeReceiptMaxBytes {
		return st, 0, 0, fmt.Errorf("receipt scan exceeds %d bytes; counts unavailable", writeReceiptMaxBytes)
	}
	reader := io.LimitReader(f, writeReceiptMaxBytes+1)
	buf := make([]byte, 32*1024)
	var size int64
	var lines int
	var tail byte
	for {
		if err := ctx.Err(); err != nil {
			return st, 0, 0, err
		}
		n, rerr := reader.Read(buf)
		size += int64(n)
		if size > writeReceiptMaxBytes {
			return st, 0, 0, fmt.Errorf("receipt scan exceeds %d bytes; counts unavailable", writeReceiptMaxBytes)
		}
		if n > 0 {
			lines += bytes.Count(buf[:n], []byte{'\n'})
			tail = buf[n-1]
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return st, 0, 0, rerr
		}
	}
	if size > 0 && tail != '\n' {
		lines++
	}
	return st, size, lines, nil
}

func replacedNote(prevBytes int64, prevLines int, prevErr error, same bool, content string) string {
	switch {
	case errors.Is(prevErr, fs.ErrNotExist):
		return "(new file)"
	case errors.Is(prevErr, errReceiptMoved):
		return "(replaced an existing file; the path changed after measurement; counts unavailable)"
	case prevErr != nil && same:
		return fmt.Sprintf("(replaced a file that could not be scanned: %v)", pathFree(prevErr))
	case prevErr != nil:
		return fmt.Sprintf("(replaced an existing file; prior measurement failed: %v)", pathFree(prevErr))
	}
	delta, lines := lineCount(content)-prevLines, "±0 lines"
	switch {
	case delta > 0:
		lines = fmt.Sprintf("+%d lines", delta)
	case delta < 0:
		lines = fmt.Sprintf("−%d lines", -delta)
	}
	return fmt.Sprintf("(replaced %d bytes; %s)", prevBytes, lines)
}

func lineCount(content string) int {
	if content == "" {
		return 0
	}
	n := strings.Count(content, "\n")
	if !strings.HasSuffix(content, "\n") {
		n++
	}
	return n
}

func makeParents(path string) ([]string, error) {
	return firewall.MakeParents(firewall.Local, path, 0o755)
}

func created(parents []string) string {
	if len(parents) == 0 {
		return ""
	}
	return " (created " + counted(len(parents), "parent directory", "parent directories") + ")"
}

func unmake(parents []string) error {
	return firewall.Unmake(firewall.Local, parents)
}

func (t *WriteTool) madeKept(ctx context.Context, dst string, madeDst bool, parents []string) error {
	return madeKeptBy(ctx, t.kept, dst, madeDst, parents)
}

func madeKeptBy(ctx context.Context, kept func(context.Context, string) error, dst string, madeDst bool, parents []string) error {
	if kept == nil {
		return nil
	}
	return firewall.MadeKept(func(p string) error { return kept(ctx, p) }, dst, madeDst, len(parents) > 0)
}

func refuseMade(to string, kept error, made string, undo error) Result {
	if undo != nil {
		return Result{Error: fmt.Sprintf("access denied: %s%v; taking back what this call made at %s failed, and some of it may be left: %v", to, kept, made, pathFree(undo))}
	}
	return Refusal(ReasonPathRefused, "access denied: "+to+kept.Error())
}

func rolledBack(ctx context.Context, why string, tried bool, undo, cleanup error) string {
	if undo != nil {
		logsink.WarnCtx(ctx, "tools.error", "write move: moving it back to file_path failed: %v", undo)
	}
	if cleanup != nil {
		logsink.WarnCtx(ctx, "tools.error", "write move: folders made to hold to were not all removed: %v", cleanup)
	}
	switch {
	case !tried:
		return why + "; what lies at to is no longer what this call moved there, so it was not moved back, and where it is now is not known"
	case undo != nil:
		return why + "; moving it back to file_path failed, so it may still be at to"
	case cleanup != nil:
		return why + "; it was moved back to file_path, and nothing was moved, but folders this call made to hold to could not all be removed"
	}
	return why + "; it was moved back to file_path, and nothing was moved"
}

func (t *WriteTool) heldIn(ctx context.Context) func(string, os.FileInfo, *os.File) error {
	if t.held == nil {
		return nil
	}
	return func(path string, file os.FileInfo, by *os.File) error { return t.held(ctx, path, file, by) }
}

func (t *WriteTool) askAt(ctx context.Context, path string) error {
	held := t.heldIn(ctx)
	admitted, bound := ctx.Value(admittedKey{}).(admittedEntry)
	if held == nil && !bound {
		return nil
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if held != nil {
		if err := held(path, st, nil); err != nil {
			return err
		}
	}
	if bound {
		return admitted.still(path, st)
	}
	return nil
}

func stopped(nothing string, err, undo error) Result {
	if undo != nil {
		return Result{Error: fmt.Sprintf("%s: %v; taking back the directories this call made failed, and some may be left: %v", nothing, pathFree(err), pathFree(undo))}
	}
	return Result{Error: nothing + ": " + pathFree(err).Error()}
}

func refuseOr(err error) Result {
	if heldKept(err) {
		return Refusal(ReasonPathRefused, "access denied: "+err.Error())
	}
	return Result{Error: pathFree(err).Error()}
}

func refuseMadeOr(to string, err error, made string, undo error) Result {
	if heldKept(err) {
		return refuseMade(to, err, made, undo)
	}
	if undo != nil {
		return Result{Error: fmt.Sprintf("%v; taking back what this call made at %s failed, and some of it may be left: %v", pathFree(err), made, pathFree(undo))}
	}
	return Result{Error: pathFree(err).Error()}
}

type sourceKept struct{ error }

func (s *sourceKept) Unwrap() error { return s.error }

func side(err error) string {
	var source *sourceKept
	if errors.As(err, &source) {
		return ""
	}
	return "to "
}

func heldKept(err error) bool {
	var kept *SubstrateError
	var unchecked *firewall.UncheckedError
	var login *LoginPlaceError
	return errors.As(err, &kept) || errors.As(err, &unchecked) || errors.As(err, &login) || errors.Is(err, errNotAdmittedEntry) || errors.Is(err, errNothingAdmitted)
}

func stillMade(path string, made fs.FileInfo) bool {
	if made == nil {
		return false
	}
	var now fs.FileInfo
	var err error
	if made.IsDir() {
		now, err = handleStat(path)
	} else {
		now, err = os.Lstat(path)
	}
	return err == nil && os.SameFile(made, now)
}

type tree struct {
	files, links, dirs int
	other              int
	denied             int
	unreadable         int
}

func (t *WriteTool) survey(ctx context.Context, dir, dst string) (tree, error) {
	var c tree
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			c.unreadable++
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == dir {
			return nil
		}
		if t.deny != nil && (t.deny(ctx, p) || dst != "" && t.deny(ctx, filepath.Join(dst, walkRel(dir, p)))) {
			c.denied++
		}
		switch {
		case d.IsDir():
			c.dirs++
		case d.Type()&fs.ModeSymlink != 0:
			c.links++
		case d.Type().IsRegular():
			c.files++
		default:
			c.other++
		}
		return nil
	})
	return c, err
}

func (c tree) refusal(_, done string) string {
	if why := c.reason(); why != "" {
		return why + "; nothing was " + done
	}
	return ""
}

func (c tree) reason() string {
	switch {
	case c.denied > 0:
		return fmt.Sprintf("%d path(s) inside file_path are kept by the host (on the substrate floor, or among the places the shell's wall keeps)", c.denied)
	case c.unreadable > 0:
		return fmt.Sprintf("%d path(s) inside file_path could not be read", c.unreadable)
	}
	return ""
}

func (c tree) empty() bool { return c.files+c.links+c.dirs+c.other == 0 }

func (c tree) String() string {
	var parts []string
	if n := c.files + c.other; n > 0 {
		parts = append(parts, counted(n, "file", "files"))
	}
	if c.links > 0 {
		parts = append(parts, counted(c.links, "link", "links"))
	}
	if c.dirs > 0 {
		parts = append(parts, counted(c.dirs, "directory", "directories"))
	}
	switch len(parts) {
	case 0:
		return "nothing"
	case 1:
		return parts[0]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

func (t *WriteTool) delete(ctx context.Context, path string, recursive bool) (Result, error) {
	if t.window != nil {
		t.window("gate", path)
	}
	st, err := os.Lstat(path)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	if !st.IsDir() {
		if err := ctx.Err(); err != nil {
			return Result{Error: pathFree(err).Error()}, nil
		}
		if err := t.askAt(ctx, path); err != nil {
			return refuseOr(err), nil
		}
		if err := os.Remove(path); err != nil {
			return Result{Error: pathFree(err).Error()}, nil
		}
		what := "file"
		if st.Mode()&fs.ModeSymlink != 0 {
			what = "link"
		}
		return Result{Output: "deleted the " + what + " at file_path"}, nil
	}
	c, err := t.survey(ctx, path, "")
	if err != nil {
		return Result{Error: "nothing was deleted: " + pathFree(err).Error()}, nil
	}
	if why := c.refusal(path, "deleted"); why != "" {
		return Result{Error: why}, nil
	}
	if err := ctx.Err(); err != nil {
		return Result{Error: "nothing was deleted: " + pathFree(err).Error()}, nil
	}
	if c.empty() {
		if err := t.askAt(ctx, path); err != nil {
			return refuseOr(err), nil
		}
		if err := os.Remove(path); err != nil {
			return Result{Error: pathFree(err).Error()}, nil
		}
		return Result{Output: "deleted the empty directory at file_path"}, nil
	}
	if !recursive {
		return Result{Error: fmt.Sprintf("file_path is a directory holding %s; pass recursive=true to delete it and everything in it", c)}, nil
	}
	if err := t.askAt(ctx, path); err != nil {
		return refuseOr(err), nil
	}
	if err := os.RemoveAll(path); err != nil {
		return Result{Error: fmt.Sprintf("deleting file_path failed part-way, and some of it may be gone: %v", pathFree(err))}, nil
	}
	return Result{Output: fmt.Sprintf("deleted file_path and the %s under it", c)}, nil
}

func (t *WriteTool) move(ctx context.Context, from, to string) (Result, error) {
	if t.window != nil {
		t.window("gate", from)
	}
	st, err := os.Lstat(from)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}

	_ = os.SameFile(st, st)

	kept := t.kept
	if st.Mode()&fs.ModeSymlink != 0 && t.kept != nil && t.keptEntry != nil {
		kept = func(ctx context.Context, p string) error {
			if p == to {
				return t.keptEntry(ctx, p)
			}
			return t.kept(ctx, p)
		}
	}
	if filepath.Clean(from) == filepath.Clean(to) {
		return Result{Error: "file_path and to are the same path; nothing was moved"}, nil
	}
	var c tree
	dst, dstErr := os.Lstat(to)
	if st.IsDir() {
		if within(resolveForContainment(from), resolveForContainment(to)) {
			return Result{Error: "to is inside file_path; a directory cannot move into itself"}, nil
		}
		if dstErr == nil {
			return Result{Error: "to already exists; a directory moves to a new path"}, nil
		}
		if c, err = t.survey(ctx, from, to); err != nil {
			return Result{Error: "nothing was moved: " + pathFree(err).Error()}, nil
		}
		if why := c.refusal(from, "moved"); why != "" {
			return Result{Error: why}, nil
		}
	} else if dstErr == nil && dst.IsDir() {
		return Result{Error: "to is a directory; to names the new path itself: the directory and the name it takes there"}, nil
	}
	parents, err := makeParents(to)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	if t.window != nil {
		t.window("parents", to)
	}
	rename := t.rename
	if rename == nil {
		rename = os.Rename
	}
	if err := ctx.Err(); err != nil {
		return stopped("nothing was moved", err, unmake(parents)), nil
	}
	if err := t.askAt(ctx, from); err != nil {
		return refuseMadeOr("", err, "to", unmake(parents)), nil
	}

	if kept != nil {
		if err := kept(ctx, to); err != nil {
			return refuseMadeOr("to ", err, "to", unmake(parents)), nil
		}
	}
	across := ""
	if err := rename(from, to); err != nil {
		if !errors.Is(err, errCrossDevice) {
			if kept := madeKeptBy(ctx, kept, to, false, parents); kept != nil {
				return refuseMade("to ", kept, "to", unmake(parents)), nil
			}
			return Result{Error: pathFree(err).Error()}, nil
		}

		made, cerr := carry(ctx, from, to, st, c, dstErr != nil, t.heldIn(ctx))
		if kept := madeKeptBy(ctx, kept, to, made != nil, parents); kept != nil {
			var undo error
			if stillMade(to, made) {
				undo = os.RemoveAll(to)
			}
			return refuseMade("to ", kept, "to", errors.Join(undo, unmake(parents))), nil
		}
		if heldKept(cerr) {
			var undo error
			if stillMade(to, made) {
				undo = os.RemoveAll(to)
			}
			return refuseMade(side(cerr), cerr, "to", errors.Join(undo, unmake(parents))), nil
		}
		if cerr != nil {
			return Result{Error: fmt.Sprintf("file_path and to are on different filesystems, and copying failed: %v; file_path is unchanged", pathFree(cerr))}, nil
		}

		if err := t.askAt(ctx, from); err != nil {
			var undo error
			if stillMade(to, made) {
				undo = os.RemoveAll(to)
			}
			return refuseMadeOr("", err, "to", errors.Join(undo, unmake(parents))), nil
		}
		if err := os.RemoveAll(from); err != nil {
			return Result{Error: fmt.Sprintf("copied file_path to the destination across filesystems, but could not remove file_path: %v", pathFree(err))}, nil
		}
		across = " (across filesystems: copied, then removed)"
	} else if dstErr != nil {

		if kept := madeKeptBy(ctx, kept, to, true, parents); kept != nil {
			tried := stillMade(to, st)
			var undo error
			if tried {
				undo = rename(to, from)
			}
			cleanup := unmake(parents)
			if tried && undo == nil && cleanup == nil {

				return Refusal(ReasonPathRefused, rolledBack(ctx, "access denied: to "+kept.Error(), true, nil, nil)), nil
			}
			return Result{Error: rolledBack(ctx, "access denied: to "+kept.Error(), tried, undo, cleanup)}, nil
		}

		if st.IsDir() && t.deny != nil {
			if after, serr := t.survey(ctx, to, from); serr != nil || after.refusal(from, "moved") != "" {
				tried := stillMade(to, st)
				var undo error
				if tried {
					undo = rename(to, from)
				}
				cleanup := unmake(parents)
				why := "file_path changed after it was surveyed: " + after.reason()
				if serr != nil {

					logsink.WarnCtx(ctx, "tools.error", "write move: file_path could not be surveyed again after the move: %v", serr)
					why = "file_path could not be surveyed again after the move"
				}
				return Result{Error: rolledBack(ctx, why, tried, undo, cleanup)}, nil
			}
		}
	}
	made := created(parents)
	switch {
	case st.IsDir() && c.empty():
		return Result{Output: "moved the empty directory at file_path to the destination" + across + made}, nil
	case st.IsDir():
		return Result{Output: fmt.Sprintf("moved file_path to the destination with the %s under it", c) + across + made}, nil
	case dstErr == nil:
		return Result{Output: "moved file_path to the destination, replacing the file there" + across + made}, nil
	}
	return Result{Output: "moved file_path to the destination" + across + made}, nil
}

func carry(ctx context.Context, from, to string, st fs.FileInfo, c tree, fresh bool, held func(string, os.FileInfo, *os.File) error) (fs.FileInfo, error) {
	switch {
	case st.IsDir():
		if c.other > 0 {
			return nil, fmt.Errorf("file_path holds %d FIFO(s), socket(s) or device(s), which no copy carries", c.other)
		}
		return copyTree(ctx, from, to, held)
	case st.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(from)
		if err != nil {
			return nil, err
		}
		if err := os.Symlink(target, to); err != nil {
			return nil, err
		}
		return os.Lstat(to)
	case st.Mode().IsRegular():
		_, made, err := copyFile(ctx, from, to, fresh, held)
		return made, err
	}
	return nil, errors.New("file_path is not a file, a directory or a link")
}

func (t *WriteTool) copy(ctx context.Context, from, to string, recursive bool) (Result, error) {
	if t.window != nil {
		t.window("gate", from)
	}
	st, err := os.Stat(from)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	if filepath.Clean(from) == filepath.Clean(to) {
		return Result{Error: "file_path and to are the same path; nothing was copied"}, nil
	}
	dst, dstErr := os.Lstat(to)
	if st.IsDir() {
		root := resolveForContainment(from)
		switch {
		case !recursive:
			return Result{Error: "file_path is a directory; pass recursive=true to copy it and everything in it"}, nil
		case within(root, resolveForContainment(to)):
			return Result{Error: "to is inside file_path; a directory cannot be copied into itself"}, nil
		case dstErr == nil:
			return Result{Error: "to already exists; a directory is copied to a new path"}, nil
		}
		c, err := t.survey(ctx, root, to)
		if err != nil {
			return Result{Error: "nothing was copied: " + pathFree(err).Error()}, nil
		}
		if why := c.refusal(from, "copied"); why != "" {
			return Result{Error: why}, nil
		}
		if c.other > 0 {
			return Result{Error: fmt.Sprintf("file_path holds %d FIFO(s), socket(s) or device(s), which no copy carries; nothing was copied", c.other)}, nil
		}
		parents, err := makeParents(to)
		if err != nil {
			return Result{Error: pathFree(err).Error()}, nil
		}
		made, cerr := copyTree(ctx, root, to, t.heldIn(ctx))
		if kept := t.madeKept(ctx, to, made != nil, parents); kept != nil {
			var undo error
			if stillMade(to, made) {
				undo = os.RemoveAll(to)
			}
			return refuseMade("to ", kept, "to", errors.Join(undo, unmake(parents))), nil
		}
		if heldKept(cerr) {
			var undo error
			if stillMade(to, made) {
				undo = os.RemoveAll(to)
			}
			return refuseMade(side(cerr), cerr, "to", errors.Join(undo, unmake(parents))), nil
		}
		if cerr != nil {
			return Result{Error: fmt.Sprintf("copying file_path failed: %v", pathFree(cerr))}, nil
		}
		return Result{Output: fmt.Sprintf("copied file_path to the destination with the %s under it", c) + created(parents)}, nil
	}
	if !st.Mode().IsRegular() {
		return Result{Error: "file_path is not a regular file; nothing was copied"}, nil
	}
	if dstErr == nil && dst.IsDir() {
		return Result{Error: "to is a directory; to names the new path itself: the directory and the name it takes there"}, nil
	}
	if dstErr == nil && os.SameFile(st, dst) {
		return Result{Error: "file_path and to are the same file; nothing was copied"}, nil
	}
	parents, err := makeParents(to)
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	if t.window != nil {
		t.window("parents", to)
	}
	if err := ctx.Err(); err != nil {
		return stopped("nothing was copied", err, unmake(parents)), nil
	}
	n, made, err := copyFile(ctx, from, to, dstErr != nil, t.heldIn(ctx))
	if heldKept(err) {
		var undo error
		if stillMade(to, made) {
			undo = os.Remove(to)
		}
		return refuseMade(side(err), err, "to", errors.Join(undo, unmake(parents))), nil
	}
	if kept := t.madeKept(ctx, to, made != nil, parents); kept != nil {
		var undo error
		if stillMade(to, made) {
			undo = os.Remove(to)
		}
		return refuseMade("to ", kept, "to", errors.Join(undo, unmake(parents))), nil
	}
	if err != nil {
		return Result{Error: pathFree(err).Error()}, nil
	}
	was := "new file"
	if made == nil {
		was = "replaced a file"
	}
	return Result{Output: fmt.Sprintf("copied file_path to the destination (%d bytes; %s)", n, was) + created(parents)}, nil
}

func copyFile(ctx context.Context, from, to string, fresh bool, held func(string, os.FileInfo, *os.File) error) (int64, fs.FileInfo, error) {
	in, src, err := openRegular(from)
	if err != nil {
		return 0, nil, err
	}
	defer in.Close()

	if held != nil {
		if kept := held(from, src, in); kept != nil {
			return 0, nil, &sourceKept{kept}
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	perm := src.Mode().Perm()
	out, made, err := openForCopy(to, perm, fresh, held)
	if err != nil {
		return 0, made, err
	}
	effect := "was emptied for the copy"
	if made != nil {
		effect = "was created for the copy"
	}
	n, err := io.Copy(out, ctxReader{ctx, in})
	if err == nil && made != nil && runtime.GOOS != "windows" {

		err = out.Chmod(perm)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return n, made, fmt.Errorf("%w; to %s and holds %d of the %d bytes of file_path", pathFree(err), effect, n, src.Size())
	}
	return n, made, nil
}

func copyTree(ctx context.Context, from, to string, held func(string, os.FileInfo, *os.File) error) (made fs.FileInfo, err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(from)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(to, info.Mode().Perm()|0o700); err != nil {
		return nil, err
	}
	made, err = handleStat(to)
	if err != nil {
		return nil, fmt.Errorf("%w; to was created and is left as it is", pathFree(err))
	}
	defer func() {
		if err == nil {
			return
		}
		if now, serr := handleStat(to); serr != nil || !os.SameFile(made, now) {
			made = nil
			err = fmt.Errorf("%w; the partial copy at to was not removed: it is no longer the directory this copy made", pathFree(err))
		} else if rerr := os.RemoveAll(to); rerr != nil {
			err = fmt.Errorf("%w; removing the partial copy at to failed: %v", pathFree(err), pathFree(rerr))
		} else {
			made = nil
			err = fmt.Errorf("%w; the partial copy was removed", pathFree(err))
		}
	}()
	return made, filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		dst := filepath.Join(to, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.Mkdir(dst, info.Mode().Perm()|0o700)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		}
		_, _, err = copyFile(ctx, p, dst, true, held)
		return err
	})
}

func handleStat(path string) (fs.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
