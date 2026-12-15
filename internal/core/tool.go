package core

// ToolOutputKind identifies how a raw tool result should be ingested.
type ToolOutputKind string

// Tool output kinds used by the ingestion gate.
const (
	ToolOutputFileRead ToolOutputKind = "file_read"
	ToolOutputCommand  ToolOutputKind = "command"
	ToolOutputOther    ToolOutputKind = "other"
)

// ToolOutput contains the raw result and metadata for ingestion and display.
type ToolOutput struct {
	// Outline returns declaration rows from the same source snapshot for an unbounded workspace read.
	Outline       func() []string
	Raw           string
	Kind          ToolOutputKind
	Summary       string
	Display       string // Optional transcript summary when it differs from Summary.
	FilePath      string // Workspace-relative retrieval path for a file read.
	OverwritePath string // Destination of a successful write that replaced a file.
	FirstLine     int    // One-based source line for a file read.
	ExitCode      int    // Command exit status, or -1 if unavailable.
	IsError       bool
}
