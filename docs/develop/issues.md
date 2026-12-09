# mdtoc issues

## 1. Prevent front-matter detection from swallowing real headings

**Severity:** High · **Type:** Bug

**Impact.** An indexing pipeline can silently lose entire sections of an ordinary Markdown document. The splitter accepts the first exact `---` or `...` line after a leading `---`, even if the intervening text contains Markdown or the apparent closer is inside a code fence.

**Reproduce**

~~~sh
printf '%s\n' '---' '' '# Runbook' '' 'Rollback first.' '' '---' '' '## After' |
  mdtoc --format=json -

printf '%s\n' '---' '' '# Start' '' '```text' '---' '```' '# Finish' |
  mdtoc --format=json -
~~~

**Actual.** The first command reports seven front-matter lines and returns only `After`. The second reports six front-matter lines and returns no headings. Both exit `0` with `warnings: []`.

**Acceptance criteria**

- Both examples retain the real headings at their original line numbers, or the CLI exposes an explicit way to keep the leading delimiters as Markdown and flags ambiguous automatic detection.
- A document with supported front matter still reports its original heading coordinates and correct `front_matter_lines`.
- CLI regression tests cover both reproductions and valid front matter.

[Front-matter splitter](../internal/parse/frontmatter.go#L8) · [Splitter tests](../internal/parse/frontmatter_test.go)

## 2. Document how to keep section extraction tied to the indexed snapshot

**Severity:** Medium · **Type:** Integration documentation

**Impact.** A caller can fetch the wrong text after a file changes or select the wrong section when several headings share the same display title. The file path and line count do not identify the version of the input. Parent ranges also include descendants, so fetching both can duplicate content in the model context.

**Reproduce**

```sh
printf '# Deploy\noriginal\n# Next\n' > editable.md
mdtoc --format=json -- editable.md
printf 'intro\n# Deploy\n# Next\n' > editable.md
mdtoc --format=json -- editable.md
printf '# **Deploy**\n# Deploy\n' | mdtoc --format=json -
```

**Actual.** The two file indexes have the same path and `line_count` of `3`, but the `Deploy` range moves from `1–2` to `2–2`. The stdin example produces two rows with the title `Deploy`.

**Acceptance criteria**

- Show an end-to-end example that captures the input once, indexes it through stdin, and extracts an inclusive range from those same bytes.
- Use a caller-held snapshot identifier and `start_line` as the section key. Cover LF, CRLF, and lone CR in the extraction logic.
- Show how to avoid fetching overlapping parent and descendant ranges when building context.

[Line normalization](../internal/source/source.go#L26)

## 3. Make resource limits explicit for automated callers

**Severity:** Medium · **Type:** Integration documentation

**Impact.** A depth limit can make the response small while leaving parsing costs high. Input is read through EOF, and a named pipe with no writer can block the process before any output is available.

**Reproduce**

```sh
python3 -c 'print("### heading\n" * 100000, end="")' > many.md
/usr/bin/time -f 'Peak RSS: %M KiB' mdtoc --format=json -- many.md > full.json
/usr/bin/time -f 'Peak RSS: %M KiB' mdtoc --format=json -L 1 -- many.md > shallow.json
wc -c full.json shallow.json

mkfifo input.fifo
timeout 5s mdtoc --format=json -- input.fifo
```

**Actual.** In three local runs, the 1.2 MB document produced about 9.1 MB of JSON and used 64–73 MiB peak RSS. With `-L 1`, the output dropped to roughly 200 bytes and zero rows, while peak RSS remained 64–71 MiB. The named pipe hit the five-second timeout.

**Acceptance criteria**

- CLI documentation states that `--depth` filters emitted rows after the full input has been parsed and the outline has been built.
- An automation example shows how to bound input bytes, subprocess runtime, and captured output independently. It supplies an input snapshot with a known end.

[Reader](../internal/source/source.go#L26) · [CLI pipeline](../internal/cli/cli.go#L105)

## 4. Document how to detect incomplete JSON after stdout closes early

**Severity:** Low · **Type:** Integration documentation

**Impact.** A caller that treats the exit code alone as proof of success can accept a truncated index. Silent success on a closed pipe is documented and works for consumers such as `head`.

**Reproduce**

```sh
python3 - <<'PY'
import pathlib
import subprocess
import tempfile

with tempfile.TemporaryDirectory() as directory:
    path = pathlib.Path(directory) / "many.md"
    path.write_bytes(b"### heading\n" * 100000)
    with subprocess.Popen(
        ["mdtoc", "--format=json", "--", str(path)], stdout=subprocess.PIPE
    ) as process:
        prefix = process.stdout.read(64)
        process.stdout.close()
        print(process.wait(timeout=5), repr(prefix))
PY
```

**Actual.** The process exits `0` while the captured prefix is invalid JSON.

**Acceptance criteria**

- The JSON integration example requires one complete, decodable object with a supported `schema_version` before consuming any rows.
- The example rejects truncated JSON even when the subprocess exits `0`.

[Closed-pipe handling](../internal/cli/errors.go#L31)

## 5. Explain what an empty outline means for document coverage

**Severity:** Low · **Type:** Integration documentation

**Impact.** A pipeline that uses an empty `headings` array to skip a document can miss useful content. The parser indexes document-level Markdown headings. Headings embedded in blockquotes, lists, or raw HTML can coexist with an empty outline.

**Reproduce**

```sh
printf '%s\n' '> # Quoted' '' '- # Listed' '' '<h1>HTML heading</h1>' |
  mdtoc --format=json -
```

**Actual.** The tool exits `0` with `total_headings: 0`, `headings: []`, and a `preamble` spanning the body.

**Acceptance criteria**

- The JSON integration example explains that an empty outline means zero recognized document-level headings.
- It shows how a caller that needs full document coverage can use `preamble` or the retained input when no heading rows are available.

[Document-level traversal](../internal/parse/parse.go#L24)
