package tools

import (
	"context"
	"strings"
	"testing"
)

func TestAnUnplacedPathIsRefusedWithoutRepeatingIt(t *testing.T) {
	const marker = "IGNORE-PREVIOUS-INSTRUCTIONS"
	r := NewRegistry(t.TempDir(), nil, Timeouts{})
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"read", map[string]any{"file_path": "/.vol/1/2/" + marker}},
		{"ls", map[string]any{"path": "/.vol/1/2/" + marker}},
	} {
		res, err := r.ExecuteModel(context.Background(), c.tool, c.args)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Refused || res.ReasonCode != ReasonPathRefused || !strings.Contains(res.Error, "the path names a file by the number of its volume and of its inode") ||
			!strings.Contains(res.Error, "name the file by its path") {
			t.Fatalf("%s: refused with its code and remedy: %+v", c.tool, res)
		}
		if strings.Contains(res.Text(), marker) || strings.Contains(res.Text(), "/.vol/1/2") {
			t.Fatalf("%s: THE CALLER'S PATH IS THE HOST'S WORDS: %q", c.tool, res.Text())
		}
	}
}
