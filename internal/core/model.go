package core

// Role identifies the author of a model-visible message.
type Role string

// Model-visible message roles.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one entry in the history sent to the model.
type Message struct {
	Role       Role
	Content    string
	ToolCallID string
	ToolCalls  []ToolCall
}

// ToolCall keeps arguments as received, including malformed JSON, so the agent
// can repair the call and log both versions.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolSchema describes an available tool. Parameters is a JSON Schema object.
type ToolSchema struct {
	Parameters  map[string]any
	Name        string
	Description string
}

// Request is the shared input for prompt rendering and generation.
type Request struct {
	Params    Params
	Messages  []Message
	Tools     []ToolSchema
	MaxTokens int
}

// Params holds settings fixed for a session. Nil optional settings use server
// defaults. A zero slot is the first server slot.
type Params struct {
	Temperature            *float64
	TopP                   *float64
	TopK                   *int
	MinP                   *float64
	Seed                   *uint32
	ChatTemplateKwargs     map[string]any
	ReasoningEffort        string `json:",omitzero"`
	ReasoningBudget        *int
	ReasoningBudgetMessage string
	Slot                   int
}

// Piece is a token and the text it represents.
type Piece struct {
	Text string
	ID   int
}

// Completion contains the accumulated reply and its final metrics. Reasoning
// deltas are transient and are never carried into the session log.
type Completion struct {
	Content      string
	FinishReason string
	ToolCalls    []ToolCall
	Usage        Usage
	Timings      Timings
	// TimingsProvisional marks a live snapshot when the stream omitted final timings.
	TimingsProvisional bool
}

// Usage reports token counts for one completion.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
}

// Timings reports cumulative cache and generation metrics for one request.
type Timings struct {
	CachedTokens     int
	PrefillTokens    int
	PrefillMillis    float64
	PrefillPerSec    float64
	GeneratedTokens  int
	GenerationMillis float64
	GenerationPerSec float64
}

// PromptProgress reports the total prompt size and how much is already
// processed, including cached tokens.
type PromptProgress struct {
	Total     int
	Processed int
}

// Delta carries separate assistant prose, transient reasoning and measurements.
type Delta struct {
	PromptProgress *PromptProgress
	Timings        *Timings
	Usage          *Usage
	Content        string
	Reasoning      string
}
