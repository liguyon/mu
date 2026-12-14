# llama-server router mode cheatsheet

This summarizes the “Using multiple models” section of `llama-server-README.md` and related details useful when operating or integrating with a router.

## Deployment

### Start and configure the router

Start `llama-server` without `-m` or another model selection to run it in router mode. The router discovers models from:

- The model cache (`LLAMA_CACHE`)
- A local GGUF directory configured with `--models-dir`
- A preset file configured with `--models-preset`

Models with multiple GGUF shards or a multimodal projector belong in a subdirectory under `--models-dir`. A projector file name must start with `mmproj`.

Command-line options and environment variables given to the router are inherited by its model instances. Presets can set shared defaults in `[*]` and overrides in model-specific sections. Command-line options take precedence over preset options; model-specific options take precedence over preset-wide options. Presets can also set `load-on-startup`, `stop-timeout`, and `dedup-cache-models`.

### Model loading and resource limits

- `--models-max N` limits the number of models loaded simultaneously (default 4; `0` means unlimited). When the limit requires space, the router unloads least-recently-used idle models. A model serving requests is not unloaded.
- By default, a request automatically loads its named model if needed. Disable this with `--no-models-autoload`, or override it on an individual request with `autoload=true` or `autoload=false`.
- By default, the router limits model count but does not budget device memory. `--models-memory-margin N` enables memory-based eviction and aims to leave `N` MiB free on each device. It unloads idle models until the new model’s minimum measured requirement fits. If that still cannot fit, it attempts the load and the model instance's `--fit` setting decides what can be allocated.
- `--fit` is on by default and adjusts unset settings to fit available device memory. A model usually takes the largest context that fits when it loads. Pin a context with `-c` in its preset when it should leave room for other models.
- Memory measurements are estimates. Multimodal projector (`mmproj`) memory is not included yet. A model’s `/models` `memory` field exposes `min`, `max`, and, while loaded, `effective` measurements.

`--models-max` is a model-instance limit, not a slots setting: `--parallel` / `-np` controls how many requests one instance can process concurrently. Several loaded models each consume their own resources; the router does not reserve equal GPU-memory shares for them.

### Router lifecycle endpoints

All model names below are the IDs shown by `GET /models`.

| Endpoint | Purpose |
|---|---|
| `GET /models` | List models, source details, status, architecture and available memory measurements. Use `?reload=1` to refresh against model sources and presets. |
| `POST /models/load` | Load a model; JSON body: `{"model":"MODEL_ID"}`. |
| `POST /models/unload` | Unload a model; JSON body: `{"model":"MODEL_ID"}`. Add `?wait=1` to wait until the child process exits and releases its model slot. |
| `GET /models/sse` | Stream model status, download/load progress, removals, list refreshes, and memory-measurement events (when enabled). |
| `POST /models` | Start a model download in the background. Subscribe to `/models/sse` for progress. A post can also fetch missing sidecars for a cached model. |
| `DELETE /models?model=MODEL_ID` | Delete a model from the cache. Add `&sidecar=KIND` to remove one sidecar. Preset models cannot be deleted this way. |

Posting a download is non-blocking. After it completes, refresh with `GET /models` (or `?reload=1`) to update the catalog. An interrupted or paused download can be resumed by posting it again; deleting it removes its partial files.

### Running as a service

The `llama` binary can run the router in the background (`llama service start`), report its state (`status`), stop or restart it, or run it in the foreground for a service manager. Its UNIX socket exposes the router API and service operations: `GET /service/status`, `POST /service/spawn`, `POST /service/stop`, and `GET /service/logs?model=NAME&follow=1`. The service is always a router; start models through the socket's spawn route rather than passing `-m` to the service.

## Development

### Route every model-specific request

The caller must identify the target model on every request:

- POST endpoints such as `/v1/chat/completions`, `/v1/completions`, and `/infill` use the JSON `model` field.
- GET endpoints such as `/props` and `/metrics` use the URL-encoded `model` query parameter.
- `/v1/realtime` uses the `model` query parameter too.

The same applies to utility requests made during an application turn. For example, use `GET /props?model=ENCODED_ID` to read properties for a specific model. `/props` reports that instance's generation defaults, context slots, model path, and template. `POST /props` requires the router to have been started with `--props`. The README does not define which model an unqualified `/props` request selects, so integrations should always include `model`.

`GET /v1/models` is the OpenAI-compatible model-information endpoint. In router mode use `GET /models` to enumerate the full catalog, including unloaded models; `/v1/models` describes the model instance and its metadata when loaded.

### Model identity, loading, and session behavior

Use the canonical model ID from `/models` consistently in inference bodies, query parameters, and load/unload operations. A successful load request is not necessarily proof that model initialization has completed; use the status from `/models` or events from `/models/sse` before relying on the instance. If a caller needs to load another model immediately under `--models-max`, wait for unload completion with `?wait=1`.

An application that switches models should treat the target as a distinct runtime: fetch its own `/props` and template capabilities, and re-check context/token budgets. The README documents process unload and reload, but does not describe saving or restoring the KV cache across unloads. Do not rely on KV state surviving an unload; plan for a cold model instance after it is loaded again.

### Context and concurrency settings

There is no documented router-wide hard context-size ceiling that overrides every model. Router arguments are inherited by instances, and presets can set context globally or for a particular model. Since model-specific preset options override preset-wide defaults, use per-model `c` / `ctx-size` settings when you need predictable context allocation. `--fit-ctx` is the minimum context the memory fitter may select, not a maximum; `-c` pins the context for that model.

Keep the two concurrency controls distinct: `--parallel` (also `-np`) sets an instance's request slots, while `--models-max` sets how many model instances may be loaded. A value of `--parallel 2` does not load two models.
