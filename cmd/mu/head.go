package main

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
	"github.com/liguyon/mu/internal/skill"
)

const headIntro = `Use plain text for every reply unless the user requests Markdown. Short paragraphs, no backticks, bullets, headings, or emphasis.

You are an agent running inside mu, a harness that provides you with tools to work on the user's filesystem.

Skills (load when relevant):`

const headNotesIntro = "The notes below were written by the user and the workspace. They are reference, not a description of you. Workspace notes override user notes; the user's requests override both."

type sessionHead struct {
	skills     *skill.Registry
	index      []core.SkillIndexEntry
	system     string
	schemaHash string
	tokens     headTokens
}

type headTokens struct {
	schemaCosts     []core.TokenCost
	core            int
	coreWithSchemas int
	total           int
}

func (t headTokens) diagnostics(index []core.SkillIndexEntry) *core.HeadDiagnostics {
	costs := make([]core.TokenCost, len(t.schemaCosts))
	copy(costs, t.schemaCosts)
	return &core.HeadDiagnostics{
		Core: t.core, SchemaTokens: t.coreWithSchemas - t.core,
		UserContent: t.total - t.coreWithSchemas, Total: t.total,
		SchemaCosts: costs, SkillIndex: append([]core.SkillIndexEntry(nil), index...),
	}
}

func (t headTokens) report(limit int) string {
	return formatHeadMetrics(t.core, t.coreWithSchemas-t.core, t.total-t.coreWithSchemas, t.total, limit)
}

func formatHeadMetrics(coreTokens, schemas, userContent, total, limit int) string {
	return fmt.Sprintf("core %d, schemas %d, user content %d, total %d, cap %d, user allowance %d tokens",
		coreTokens, schemas, userContent, total, limit, limit-coreTokens-schemas)
}

// normalizeSchemas gives startup and replay the same JSON value types.
func normalizeSchemas(schemas []core.ToolSchema) ([]core.ToolSchema, error) {
	data, err := json.Marshal(schemas)
	if err != nil {
		return nil, fmt.Errorf("encode tool schemas: %w", err)
	}
	var normalized []core.ToolSchema
	if err := json.Unmarshal(data, &normalized); err != nil {
		return nil, fmt.Errorf("normalize tool schemas: %w", err)
	}
	return normalized, nil
}

func buildHead(ctx context.Context, client *server.Client, workspace string, req core.Request, diagnostics io.Writer) (sessionHead, error) {
	userDir, err := config.UserDir()
	if err != nil {
		return sessionHead{}, err
	}
	registry := skill.New(workspace, filepath.Join(userDir, "skills"))
	system, entries, err := assembleHead(workspace, userDir, registry, diagnostics)
	if err != nil {
		return sessionHead{}, err
	}
	hash, err := schemaHash(req.Tools)
	if err != nil {
		return sessionHead{}, err
	}
	tokens, err := measureHead(ctx, client, req, workspace, system)
	if err != nil {
		return sessionHead{}, err
	}
	index := make([]core.SkillIndexEntry, 0, len(entries))
	for _, entry := range entries {
		index = append(index, core.SkillIndexEntry{Name: entry.Name, Description: entry.Description})
	}
	return sessionHead{skills: registry, index: index, system: system, schemaHash: hash, tokens: tokens}, nil
}

func schemaHash(schemas []core.ToolSchema) (string, error) {
	encoded, err := json.Marshal(schemas, json.Deterministic(true))
	if err != nil {
		return "", fmt.Errorf("encode tool schemas: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(encoded)), nil
}

func measureFrozenHead(ctx context.Context, model agent.Model, workspace string, snapshot core.HeadSnapshot) (core.HeadSnapshot, error) {
	hash, err := schemaHash(snapshot.ToolSchemas)
	if err != nil {
		return core.HeadSnapshot{}, err
	}
	req := core.Request{Tools: snapshot.ToolSchemas}
	if settings := snapshot.RequestSettings; settings != nil {
		req.Params, req.MaxTokens = settings.Params, settings.MaxTokens
	}
	headCtx, cancelHead := context.WithTimeout(ctx, headCheckTimeout)
	defer cancelHead()
	tokens, err := measureHead(headCtx, model, req, workspace, snapshot.Head)
	if err != nil {
		return core.HeadSnapshot{}, fmt.Errorf("measure narrowed session head: %w", err)
	}
	var index []core.SkillIndexEntry
	if snapshot.Diagnostics != nil {
		index = snapshot.Diagnostics.SkillIndex
	}
	snapshot.ToolSchemaHash = hash
	snapshot.Diagnostics = tokens.diagnostics(index)
	return snapshot, nil
}

func assembleHead(workspace, userDir string, registry *skill.Registry, diagnostics io.Writer) (string, []skill.Entry, error) {
	userNotes, err := loadHeadNotes(userDir)
	if err != nil {
		return "", nil, err
	}
	workspaceNotes, err := loadHeadNotes(workspace)
	if err != nil {
		return "", nil, err
	}

	entries, collisions, scanErr := registry.Scan()
	for _, collision := range collisions {
		if _, err := fmt.Fprintln(diagnostics, collision); err != nil {
			return "", nil, errors.Join(scanErr, fmt.Errorf("report skill collision: %w", err))
		}
	}
	if scanErr != nil {
		return "", nil, scanErr
	}
	return formatHead(workspace, entries, userNotes, workspaceNotes), entries, nil
}

func formatHead(workspace string, entries []skill.Entry, userNotes, workspaceNotes []byte) string {
	var system strings.Builder
	system.WriteString(headIntro)
	for _, entry := range entries {
		system.WriteString("\n" + entry.Name + ": " + entry.Description)
	}
	system.WriteString("\n\n" + headNotesIntro + "\n\n")
	for i, notes := range []struct {
		tag  string
		body []byte
	}{
		{"user_notes", userNotes},
		{"workspace_notes", workspaceNotes},
	} {
		if i > 0 {
			system.WriteString("\nCurrent working directory: " + workspace + "\n")
		}
		system.WriteString("<" + notes.tag + ">\n")
		system.Write(notes.body)
		if len(notes.body) > 0 && notes.body[len(notes.body)-1] != '\n' {
			system.WriteByte('\n')
		}
		system.WriteString("</" + notes.tag + ">")
	}
	return system.String()
}

func loadHeadNotes(dir string) ([]byte, error) {
	path := filepath.Join(dir, "AGENTS.md")
	data, err := readHeadInstructions(path)
	if err != nil {
		return nil, fmt.Errorf("read instructions at %s: %w", path, err)
	}
	return data, nil
}

func readHeadInstructions(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		if _, linkErr := os.Lstat(path); errors.Is(linkErr, os.ErrNotExist) {
			return nil, nil
		}
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	return os.ReadFile(path)
}

func measureHead(ctx context.Context, client agent.Model, req core.Request, workspace, system string) (headTokens, error) {
	req.Messages = []core.Message{{Role: core.RoleSystem, Content: formatHead(workspace, nil, nil, nil)}}
	coreOnly := req
	coreOnly.Tools = nil
	coreCount, err := countHead(ctx, client, coreOnly, "core")
	if err != nil {
		return headTokens{}, err
	}
	coreWithSchemas, err := countHead(ctx, client, req, "core with schemas")
	if err != nil {
		return headTokens{}, err
	}
	schemaCosts := make([]core.TokenCost, 0, len(req.Tools))
	previous := coreCount
	for index, schema := range req.Tools {
		partial := req
		partial.Tools = req.Tools[:index+1]
		count, countErr := countHead(ctx, client, partial, "schema "+schema.Name)
		if countErr != nil {
			return headTokens{}, countErr
		}
		schemaCosts = append(schemaCosts, core.TokenCost{Name: schema.Name, Tokens: count - previous})
		previous = count
	}
	req.Messages[0].Content = system
	total, err := countHead(ctx, client, req, "full")
	if err != nil {
		return headTokens{}, err
	}
	return headTokens{core: coreCount, coreWithSchemas: coreWithSchemas, total: total, schemaCosts: schemaCosts}, nil
}

func countHead(ctx context.Context, client agent.Model, req core.Request, part string) (int, error) {
	prompt, err := client.Render(ctx, req)
	if err != nil {
		return 0, fmt.Errorf("render %s head: %w", part, err)
	}
	pieces, err := client.Tokenize(ctx, prompt)
	if err != nil {
		return 0, fmt.Errorf("tokenize %s head: %w", part, err)
	}
	return len(pieces), nil
}
