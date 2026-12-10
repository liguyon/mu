package tool_test

import (
	"path/filepath"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestEditWhitespace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		file        string
		old         string
		replacement string
		want        string
		why         string
		next        string
	}{
		{
			name:        "trailing spaces and tabs",
			file:        "before\nalpha \t\nbeta\nend\n",
			old:         "alpha\nbeta",
			replacement: "gamma\ndelta",
			want:        "before\ngamma\ndelta\nend\n",
		},
		{
			name:        "CRLF replacement",
			file:        "before\r\nalpha\r\nbeta\r\nend\r\n",
			old:         "alpha\nbeta",
			replacement: "gamma\ndelta",
			want:        "before\r\ngamma\r\ndelta\r\nend\r\n",
		},
		{
			name:        "uniform indentation added",
			file:        "before\n    alpha\n      beta\nend\n",
			old:         "alpha\n  beta",
			replacement: "gamma\n    delta",
			want:        "before\n    gamma\n        delta\nend\n",
		},
		{
			name:        "uniform indentation removed",
			file:        "before\nalpha\n  beta\nend\n",
			old:         "    alpha\n      beta",
			replacement: "    gamma\n        delta",
			want:        "before\ngamma\n    delta\nend\n",
		},
		{
			name:        "exact match takes priority",
			file:        "alpha\nbeta\n  alpha\n  beta\n",
			old:         "alpha\nbeta",
			replacement: "exact",
			want:        "exact\n  alpha\n  beta\n",
		},
		{
			name:        "ambiguous tolerant matches",
			file:        "  alpha\n  beta\nbetween\n\talpha\n\tbeta\n",
			old:         "alpha\nbeta",
			replacement: "ambiguous",
			why:         "matches 2 places (lines 1, 4)",
			next:        "add surrounding lines",
		},
		{
			name:        "inconsistent indentation",
			file:        "  alpha\n    beta\n",
			old:         "alpha\nbeta",
			replacement: "inconsistent",
			why:         "does not match",
			next:        "copy",
		},
		{
			name:        "internal whitespace",
			file:        "alpha  beta\n",
			old:         "alpha beta",
			replacement: "internal",
			why:         "does not match",
			next:        "copy",
		},
		{
			name:        "partial line",
			file:        "prefix alpha\r\nbeta suffix\r\n",
			old:         "alpha\nbeta",
			replacement: "partial",
			why:         "does not match",
			next:        "copy",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, notesFile)
			putFile(t, path, tc.file)
			got := tool.New(root, nil).Run(t.Context(), call(t, editTool, map[string]any{
				pathArg: notesFile, oldStringArg: tc.old, newStringArg: tc.replacement,
			}))
			if tc.why != "" {
				checkError(t, got, editTool, tc.why, tc.next)
				checkFile(t, path, tc.file)
				return
			}
			checkSuccess(t, got, core.ToolOutputOther, "1 replacement")
			checkFile(t, path, tc.want)
		})
	}
}
