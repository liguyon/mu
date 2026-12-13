package tool

import (
	"strings"
	"testing"
)

func TestOutlineGoNewExpression(t *testing.T) {
	source := `package example

func allocate() {
	_ = struct{ Value *uint32 }{Value: new(uint32(42))}
	_ = new(1)
}

func next() {}
`
	rows, ok := outlineGo([]byte(source))
	if !ok || len(rows) != 3 || !strings.HasSuffix(rows[1], "func allocate()") ||
		!strings.HasSuffix(rows[2], "func next()") {
		t.Fatalf("outlineGo returned %q, %t", rows, ok)
	}

	if rows, ok := outlineGo([]byte(source + "\nfunc broken(\n")); ok || len(rows) != 0 {
		t.Fatalf("outlineGo accepted unrelated invalid syntax: %q", rows)
	}
}
