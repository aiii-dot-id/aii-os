package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing/fstest"
)

func input(name string) bool {
	if name == budgetFile {
		return true
	}
	if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	elems := strings.Split(name, "/")
	for _, s := range elems[:len(elems)-1] {
		switch s {
		case ".git", "third_party", "vendor":
			return false
		}
	}
	return true
}

func fromTree(root, tree string) (fs.FS, error) {
	entries, err := git(root, "ls-tree", "-rz", "--full-tree", tree)
	if err != nil {
		return nil, err
	}
	var paths, objects []string
	for _, entry := range bytes.Split(entries, []byte{0}) {
		if len(entry) == 0 {
			continue
		}
		fields, name, ok := strings.Cut(string(entry), "\t")
		if !ok {
			return nil, fmt.Errorf("malformed Git tree entry")
		}
		if !input(name) {
			continue
		}
		parts := strings.Fields(fields)
		if len(parts) != 3 || parts[1] != "blob" || (parts[0] != "100644" && parts[0] != "100755") {
			return nil, fmt.Errorf("%s is not an ordinary Git blob", name)
		}
		paths = append(paths, name)
		objects = append(objects, parts[2])
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(strings.Join(objects, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read Git blobs: %w", err)
	}
	files := fstest.MapFS{}
	for i, name := range paths {
		header, rest, ok := bytes.Cut(out, []byte{'\n'})
		f := strings.Fields(string(header))
		if !ok || len(f) != 3 || f[0] != objects[i] || f[1] != "blob" {
			return nil, fmt.Errorf("wrong Git blob for %s", name)
		}
		n, err := strconv.Atoi(f[2])
		if err != nil || n < 0 || n >= len(rest) || rest[n] != '\n' {
			return nil, fmt.Errorf("incomplete Git blob for %s", name)
		}
		files[name] = &fstest.MapFile{Data: rest[:n]}
		out = rest[n+1:]
	}
	if len(out) != 0 {
		return nil, fmt.Errorf("unexpected Git batch output")
	}
	return files, nil
}

func fromWorktree(root string) (fs.FS, error) {
	if _, err := os.Stat(filepath.Join(root, ".git")); os.IsNotExist(err) {
		return os.DirFS(root), nil
	} else if err != nil {
		return nil, err
	}
	list, err := git(root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	files := fstest.MapFS{}
	for _, raw := range bytes.Split(list, []byte{0}) {
		name := string(raw)
		if !input(name) {
			continue
		}
		data, err := fs.ReadFile(os.DirFS(root), name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	return files, nil
}
