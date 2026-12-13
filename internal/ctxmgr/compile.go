// Package ctxmgr compiles model requests and bounds incoming session content.
package ctxmgr

import (
	"encoding/json/v2"
	"reflect"
	"slices"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
)

// HistoryFragment is one independently measured model-visible history part.
//
//nolint:govet // Preserve the fields' semantic order in diagnostic records.
type HistoryFragment struct {
	EventIndex int
	Role       core.Role
	Label      string
	Text       string
}

// VisibleHistory returns user, assistant, call-argument, and result text after
// applying all recorded fold substitutions.
//
//nolint:gocognit,cyclop // Event variants must be projected separately to preserve labels and substitutions.
func VisibleHistory(events []core.Event) []HistoryFragment {
	callMasks, resultMasks := recordedMasks(events)
	callNames := make(map[string]string)
	for _, event := range events {
		if assistant, ok := event.(*core.Assistant); ok && assistant != nil {
			for _, call := range assistant.ToolCalls {
				callNames[call.ID] = call.Name
			}
		}
	}
	var fragments []HistoryFragment
	for index, event := range events {
		switch event := event.(type) {
		case *core.User:
			if event != nil && event.Text != "" {
				fragments = append(fragments, HistoryFragment{EventIndex: index, Role: core.RoleUser, Label: "user", Text: event.Text})
			}
		case *core.Assistant:
			if event == nil {
				continue
			}
			if event.Content != "" {
				fragments = append(fragments, HistoryFragment{EventIndex: index, Role: core.RoleAssistant, Label: "assistant text", Text: event.Content})
			}
			for _, call := range event.ToolCalls {
				text := call.Arguments
				if summary, ok := callMasks[index][call.ID]; ok {
					encoded, err := json.Marshal(map[string]string{"summary": summary})
					if err == nil {
						text = string(encoded)
					}
				}
				fragments = append(fragments, HistoryFragment{EventIndex: index, Role: core.RoleAssistant, Label: call.Name + " arguments", Text: text})
			}
		case *core.ToolResult:
			if event == nil {
				continue
			}
			text := event.Text
			if replacement, ok := resultMasks[index]; ok {
				text = replacement
			}
			if text != "" {
				name := callNames[event.CallID]
				if name == "" {
					name = "tool"
				}
				fragments = append(fragments, HistoryFragment{EventIndex: index, Role: core.RoleTool, Label: name + " result", Text: text})
			}
		}
	}
	return fragments
}

// Budget holds the token limits derived from a session's working window.
type Budget struct {
	Reserve      int
	PromptCap    int
	HeadCap      int
	PerResultCap int
	InputCap     int
}

// NewBudget derives the context limits for a recorded working window.
func NewBudget(workingWindow int) Budget {
	return Budget{
		Reserve:      config.R(workingWindow),
		PromptCap:    config.P(workingWindow),
		HeadCap:      config.HeadCap(workingWindow),
		PerResultCap: config.PerResultCap(workingWindow),
		InputCap:     config.InputCap(workingWindow),
	}
}

// Compile projects the frozen head and model-visible messages from a session log.
func Compile(events []core.Event) core.Request {
	req := core.Request{Messages: make([]core.Message, 0, len(events))}
	head, settings, schemas := recordedSnapshot(events)
	if len(events) > 0 {
		if _, ok := events[0].(*core.SessionStart); ok {
			req.Messages = append(req.Messages, core.Message{Role: core.RoleSystem, Content: head})
		}
	}
	if settings != nil {
		req.Params, req.MaxTokens = settings.Params, settings.MaxTokens
	} else if start, ok := firstSessionStart(events); ok {
		req.MaxTokens = config.R(start.Wq)
	}
	req.Tools = schemas
	callMasks, resultMasks := recordedMasks(events)
	req.Messages = append(req.Messages, compileMessages(events, callMasks, resultMasks)...)
	return req
}

func firstSessionStart(events []core.Event) (*core.SessionStart, bool) {
	if len(events) == 0 {
		return nil, false
	}
	start, ok := events[0].(*core.SessionStart)
	return start, ok && start != nil
}

func recordedSnapshot(events []core.Event) (string, *core.RequestSettings, []core.ToolSchema) {
	var head string
	var settings *core.RequestSettings
	var schemas []core.ToolSchema
	for i, event := range events {
		switch event := event.(type) {
		case *core.SessionStart:
			if i == 0 && event != nil {
				head, settings, schemas = snapshotValues(event.HeadSnapshot)
			}
		case *core.Trace:
			if event != nil && event.Head != nil {
				head, settings, schemas = updateSnapshot(settings, schemas, *event.Head)
			}
		}
	}
	return head, settings, schemas
}

func snapshotValues(snapshot core.HeadSnapshot) (string, *core.RequestSettings, []core.ToolSchema) {
	return updateSnapshot(nil, nil, snapshot)
}

func updateSnapshot(settings *core.RequestSettings, schemas []core.ToolSchema, snapshot core.HeadSnapshot) (string, *core.RequestSettings, []core.ToolSchema) {
	head := snapshot.Head
	if snapshot.RequestSettings != nil {
		settings = cloneSettings(snapshot.RequestSettings)
	}
	// Legacy snapshots omit schemas and inherit the last recorded definitions.
	if snapshot.ToolSchemas != nil {
		schemas = cloneSchemas(snapshot.ToolSchemas)
	}
	return head, settings, schemas
}

func recordedMasks(events []core.Event) (map[int]map[string]string, map[int]string) {
	callMasks := make(map[int]map[string]string)
	resultMasks := make(map[int]string)
	for i, event := range events {
		fold, ok := event.(*core.Fold)
		if !ok || fold == nil {
			continue
		}
		for _, mask := range fold.Masks {
			applyMask(events, i, mask, callMasks, resultMasks)
		}
	}
	return callMasks, resultMasks
}

func applyMask(events []core.Event, foldIndex int, mask core.Mask, calls map[int]map[string]string, results map[int]string) {
	index := mask.EventIndex
	if index < 0 || index >= foldIndex {
		return
	}
	switch target := events[index].(type) {
	case *core.Assistant:
		if target == nil || mask.CallID == "" {
			return
		}
		for _, call := range target.ToolCalls {
			if call.ID == mask.CallID {
				if calls[index] == nil {
					calls[index] = make(map[string]string)
				}
				calls[index][mask.CallID] = mask.Text
				return
			}
		}
	case *core.ToolResult:
		if target != nil && (mask.CallID == "" || mask.CallID == target.CallID) {
			results[index] = mask.Text
		}
	}
}

func compileMessages(events []core.Event, callMasks map[int]map[string]string, resultMasks map[int]string) []core.Message {
	messages := make([]core.Message, 0, len(events))
	for i, event := range events {
		switch event := event.(type) {
		case *core.User:
			messages = append(messages, core.Message{Role: core.RoleUser, Content: event.Text})
		case *core.Assistant:
			calls := slices.Clone(event.ToolCalls)
			for j := range calls {
				if summary, ok := callMasks[i][calls[j].ID]; ok {
					encoded, err := json.Marshal(map[string]string{"summary": summary})
					if err == nil {
						calls[j].Arguments = string(encoded)
					}
				}
			}
			messages = append(messages, core.Message{
				Role:      core.RoleAssistant,
				Content:   event.Content,
				ToolCalls: calls,
			})
		case *core.ToolResult:
			message := core.Message{
				Role:       core.RoleTool,
				Content:    event.Text,
				ToolCallID: event.CallID,
			}
			if text, ok := resultMasks[i]; ok {
				message.Content = text
			}
			messages = append(messages, message)
		}
	}
	return messages
}

func cloneSettings(in *core.RequestSettings) *core.RequestSettings {
	if in == nil {
		return nil
	}
	out := *in
	out.Params = cloneParams(in.Params)
	return &out
}

func cloneParams(in core.Params) core.Params {
	out := in
	if in.Temperature != nil {
		value := *in.Temperature
		out.Temperature = &value
	}
	if in.TopP != nil {
		value := *in.TopP
		out.TopP = &value
	}
	if in.TopK != nil {
		value := *in.TopK
		out.TopK = &value
	}
	if in.MinP != nil {
		value := *in.MinP
		out.MinP = &value
	}
	if in.Seed != nil {
		value := *in.Seed
		out.Seed = &value
	}
	if in.ReasoningBudget != nil {
		value := *in.ReasoningBudget
		out.ReasoningBudget = &value
	}
	if in.ChatTemplateKwargs != nil {
		cloned, ok := cloneValue(in.ChatTemplateKwargs).(map[string]any)
		if ok {
			out.ChatTemplateKwargs = cloned
		}
	}
	return out
}

func cloneSchemas(in []core.ToolSchema) []core.ToolSchema {
	out := slices.Clone(in)
	for i := range out {
		if in[i].Parameters != nil {
			cloned, ok := cloneValue(in[i].Parameters).(map[string]any)
			if ok {
				out[i].Parameters = cloned
			}
		}
	}
	return out
}

func cloneValue(value any) any {
	return cloneReflect(reflect.ValueOf(value)).Interface()
}

func cloneReflect(value reflect.Value) reflect.Value {
	if !value.IsValid() {
		return value
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.New(value.Type()).Elem()
		out.Set(cloneReflect(value.Elem()))
		return out
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeMapWithSize(value.Type(), value.Len())
		iter := value.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), cloneReflect(iter.Value()))
		}
		return out
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneReflect(value.Index(i)))
		}
		return out
	case reflect.Array:
		out := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			out.Index(i).Set(cloneReflect(value.Index(i)))
		}
		return out
	case reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		out := reflect.New(value.Type().Elem())
		out.Elem().Set(cloneReflect(value.Elem()))
		return out
	case reflect.Invalid, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32,
		reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Uintptr, reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128,
		reflect.Chan, reflect.Func, reflect.String, reflect.Struct, reflect.UnsafePointer:
		return value
	}
	return value
}
