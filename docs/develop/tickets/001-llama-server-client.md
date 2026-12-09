# Implement the llama-server client

- Context:
  - `docs/plan.md:36-43`
  - `docs/architecture.md:19-23,70-129`
  - `docs/spec.md:98-101,187-226`
  - `internal/core/model.go`
  - `internal/server/testdata/llama-server/README.md`
- Scope:
  - `internal/server/` for the HTTP client, stream reader, and counter adapter
  - `internal/core/model.go` for the shared streaming delta

## Implementation tasks

- Expose `server.New(baseURL string) *Client` and `Client.Props(ctx) (server.Props, error)`. Read the per-slot window from `default_generation_settings.n_ctx`, the model from `model_alias`, and the quantization from `model_ftype`. Expose those values as `Window`, `Model`, and `Quant`.
- Add `Client.CheckStartup(ctx, minWindow int, req core.Request) (server.Props, error)` for the M1.6 composition root. The caller supplies `config.MinimumWindow` and a short, tool-bearing probe. Fetch props, enforce the minimum, then stream the probe. Return the props on success.
- Build the wire body in one private function called by both `Client.Render(ctx, req) (string, error)` and `Client.Stream(ctx, req, onDelta func(core.Delta)) (core.Completion, error)`. Include messages, tools, template arguments, configured sampling parameters, token limit, cache and slot settings, and stream usage options.
- Implement `Client.Tokenize(ctx, text) ([]core.Piece, error)`. Add `Client.Counter()` with `Count(core.Request) (int, error)` and `Pieces(string) ([]core.Piece, error)` for the architecture's counter interface.
- Read SSE through `[DONE]`, emit assistant prose through `core.Delta.Content`, assemble tool calls by index, and collect finish reason, usage, and timings. Bind the HTTP request to the supplied context.

## Acceptance tests

- `internal/server/client_test.go` uses the captured props, render, tokenize, and chat fixtures through an HTTP test server. It covers the startup threshold and probe, body equality, counter behavior, stream output and metrics, and cancellation of a stalled response.
- `internal/server/live_test.go` exercises props, startup, rendering, tokenization, and a short stream using `server_url` from the mu config. Run it with `go test ./internal/server -run '^TestLiveLlamaServer$' -v`.

## Acceptance criteria

- `Props` reports the captured window, alias, and quantization. Startup rejects 16,383 before generation and reports both the actual window and `--ctx-size`. With 16,384 it issues a tool-bearing chat request and reports any server rejection.
- `Render` and `Stream` send equivalent JSON for the same request, including `cache_prompt: true`, the pinned `id_slot`, and `stream_options.include_usage: true`.
- `Render` returns the prompt from `/apply-template`. `Tokenize` requests `add_special`, `parse_special`, and `with_pieces` and preserves token IDs and text in order. `Count` tokenizes the rendered prompt and returns its piece count. `Pieces` tokenizes the caller's text directly.
- The tool-call replay returns the complete function name, ID, and original argument string. The other replays deliver assistant prose in order and preserve the `length` and `stop` finish reasons. The completion uses the final usage and timings even when they arrive after the finish reason. Reasoning text stays out of the assistant prose and completion.
- Canceling a stream while the server is waiting to send more data returns a context cancellation error promptly and terminates the HTTP request.
- The live test skips when it cannot connect. A reachable server must accept the probe, return a prompt and token pieces, and complete a short stream with a finish reason and usage.

## Decisions

- The startup probe checks acceptance of a request containing a tool schema. Its result is independent of whether the model chooses to call the tool.
- The acceptance tests reference the planned public API directly, so the ticket-only commit is expected to fail to compile until that API exists.
- Unset optional sampling settings use server defaults. The request keeps empty tool lists and the zero slot explicit.
- The synchronous counter uses a background context because its interface does not accept a context.
- A nil stream callback discards incremental notifications. A stream that ends before `[DONE]` returns an error. Tool calls are returned in ascending index order.
- The `chat-length` replay expects the final capture’s reported rates of `23.34987910788397` prompt tokens per second and `0.0` generated tokens per second. The client preserves the reported rates without recomputing them.
