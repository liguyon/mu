package ctxmgr_test

import (
	"reflect"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/tool"
)

func TestCompileClonesTypedNestedSchemaValues(t *testing.T) {
	schemas := tool.New(t.TempDir(), nil).Schemas()
	request := ctxmgr.Compile([]core.Event{&core.SessionStart{Head: "system", ToolSchemas: schemas}})
	parameters := schemas[0].Parameters
	required, ok := parameters["required"].([]string)
	if !ok {
		t.Fatal("required schema field is not a string slice")
	}
	required[0] = "changed"
	properties := reflect.ValueOf(parameters["properties"])
	properties.SetMapIndex(reflect.ValueOf("added"), reflect.Zero(properties.Type().Elem()))

	compiledParameters := request.Tools[0].Parameters
	compiledRequired, ok := compiledParameters["required"].([]string)
	if !ok {
		t.Fatal("compiled required field is not a string slice")
	}
	if got := compiledRequired[0]; got == "changed" {
		t.Fatal("compiled required list aliases the source schema")
	}
	compiledProperties := reflect.ValueOf(compiledParameters["properties"])
	if got := compiledProperties.Len(); got == properties.Len() {
		t.Fatal("compiled properties map aliases the source schema")
	}
}
