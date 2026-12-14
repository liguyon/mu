# llama-server wire fixtures

Captured from llama.cpp build `b13016-fac2b1567`, serving
`Qwen4-35B-A3B-GGUF:UD-IQ4_XS` with Jinja and one 32,768-token slot.
JSON responses are formatted for review. The server-local model directory and
the generated media marker in `props.response.json` are replaced. SSE responses
retain the original event boundaries and values, including timings. Request
fixtures use a synthetic router ID to exercise routing independently of the
recorded display alias.

| Request | Sample | Observed shape |
| --- | --- | --- |
| `GET /props` | `props` | Per-slot window in `default_generation_settings.n_ctx`, model in `model_alias`, quant in `model_ftype` |
| `POST /apply-template` | `apply-template` | Accepts the same body as the tool-call completion, including `tools` and `chat_template_kwargs`. Returns the rendered text in `prompt`. |
| `POST /tokenize` | `tokenize` | Accepts the rendered prompt as `content`, with `add_special`, `parse_special` and `with_pieces` set to true. Returns 185 entries in `tokens`, matching the tool-call stream's `usage.prompt_tokens`. |
| `POST /v1/chat/completions` | `chat-tool-call` | Tool-call deltas repeat the call index and split the arguments across chunks. The first delta supplies the call ID and function name. |
| `POST /v1/chat/completions` | `chat-length` | `max_tokens: 1` produces `finish_reason: "length"`. |
| `POST /v1/chat/completions` | `chat-reasoning-budget` | A one-token reasoning budget causes the supplied message to appear in `delta.reasoning_content` before the answer begins. |

With `stream_options.include_usage` enabled, a chunk with empty `choices` carries
`usage` and `timings` after the chunk containing `finish_reason`. The stream
then ends with `[DONE]`.

## Reasoning parameters for M7

The live chat endpoint accepted the top-level `reasoning_budget_tokens` and
`reasoning_budget_message` fields. The reasoning fixture shows one generated
reasoning token (`The`) followed by the injected `Answer now.` across separate
reasoning deltas, then ordinary content. The observed reasoning stream therefore
includes the injected message. On this model, set
`chat_template_kwargs.enable_thinking` to true for budget mode and false for
off mode. The false setting rendered the closed `<think></think>` block in the
tool-call prompt, and the corresponding stream contained no reasoning deltas.

## Replay against a live server

Run from this directory and set `server` to the URL of the server you want to
probe and set `model` to a loaded ID from its router catalog. The tokenization request here contains the recorded prompt. To compare
token counts on another server, use the `prompt` returned by that server in
`tokenize.request.json` instead.

```sh
server=http://192.168.122.1:9931
model='your-loaded-model-id'
curl -fsS --get --data-urlencode "model=$model" "$server/props"
for endpoint in apply-template tokenize; do
  jq --arg model "$model" '.model = $model' "$endpoint.request.json" |
    curl -fsS -H 'Content-Type: application/json' --data-binary @- "$server/$endpoint"
done
for sample in chat-tool-call chat-length chat-reasoning-budget; do
  jq --arg model "$model" '.model = $model' "$sample.request.json" |
    curl -fsSN -H 'Content-Type: application/json' --data-binary @- "$server/v1/chat/completions"
done
```
