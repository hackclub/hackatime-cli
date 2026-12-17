package ai

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
)

// Zed contains parameters for detecting heartbeats from Zed logs.
type Zed ParserConfig

// Parse parses Zed logs for AI heartbeats.
func (g Zed) Parse(ctx context.Context) (Heartbeats, error) {
	home, err := aiUserHome(ctx)
	if err != nil {
		return nil, err
	}

	return parseGenericAIProvider(ctx, genericAIProvider{
		parser: g, config: ParserConfig(g), sqliteRoots: []string{zedDBPath(home)},
		sqliteTables: []string{"threads"}, sqliteEvents: zedSQLiteEvents, sqliteParserVersion: 1,
	})
}

func zedDBPath(home string) string {
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "Zed", "threads", "threads.db")
	case "windows":
		return filepath.Join(home, "AppData", "Local", "Zed", "threads", "threads.db")
	default:
		return filepath.Join(dataHome(home), "zed", "threads", "threads.db")
	}
}

// Name returns the Zed parser name.
func (Zed) Name() string { return "Zed" }

type (
	zedThread struct {
		Messages []struct {
			User *struct {
				ID      string `json:"id"`
				Content []struct {
					Text string `json:"Text"`
				} `json:"content"`
			} `json:"User"`
			Agent *struct {
				Content []struct {
					ToolUse *struct {
						ID    string `json:"id"`
						Name  string `json:"name"`
						Input struct {
							Value struct {
								Path string `json:"path"`
							} `json:"value"`
						} `json:"input"`
					} `json:"ToolUse"`
				} `json:"content"`
				ToolResults map[string]struct {
					IsError bool `json:"is_error"`
					Output  any  `json:"output"`
				} `json:"tool_results"`
			} `json:"Agent"`
		} `json:"messages"`
		// request_token_usage only keeps each request's last model call, so
		// the thread total is the one that counts every call.
		CumulativeTokenUsage *struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
		} `json:"cumulative_token_usage"`
		Model *struct {
			Model string `json:"model"`
		} `json:"model"`
		Snapshot *struct {
			Worktrees []struct {
				Path string `json:"worktree_path"`
			} `json:"worktree_snapshots"`
		} `json:"initial_project_snapshot"`
	}
)

// zedSQLiteEvents maps one Zed thread row to events. Zed rewrites the whole
// thread each time it grows and stores no per-message times, so every event
// takes the row's updated_at, and record IDs keep a rescan from counting a
// prompt, a file edit or the thread's token total twice.
func zedSQLiteEvents(_ string, row map[string]any) []genericAIEvent {
	data, ok := row["data"].([]byte)
	if !ok {
		return nil
	}

	var thread zedThread
	if err := json.Unmarshal(data, &thread); err != nil {
		return nil
	}

	base := genericAIEvent{
		sessionID: genericAIString(row["id"]),
		timestamp: genericAITime(genericAIString(row["updated_at"])),
	}
	if base.sessionID == "" || base.timestamp.IsZero() {
		return nil
	}

	if thread.Model != nil {
		base.model = thread.Model.Model
	}

	var worktrees []string

	if thread.Snapshot != nil {
		for _, worktree := range thread.Snapshot.Worktrees {
			worktrees = append(worktrees, worktree.Path)
		}
	}

	if len(worktrees) > 0 {
		base.cwd = worktrees[0]
	}

	var (
		events []genericAIEvent
		prompt *genericAIEvent
	)

	// Each prompt follows its turn's file events, so that with one shared
	// timestamp the prompt joins the file its turn worked on.
	flush := func() {
		if prompt != nil {
			events = append(events, *prompt)
			prompt = nil
		}
	}

	for _, message := range thread.Messages {
		if user := message.User; user != nil && user.ID != "" {
			flush()

			event := base
			event.recordID = "prompt:" + user.ID

			var parts []string

			for _, content := range user.Content {
				if text := strings.TrimSpace(content.Text); text != "" {
					parts = append(parts, text)
				}
			}

			event.prompt = strings.Join(parts, "\n")
			prompt = &event
		}

		agent := message.Agent
		if agent == nil {
			continue
		}

		for _, content := range agent.Content {
			tool := content.ToolUse
			if tool == nil || tool.ID == "" || !zedFileTool(tool.Name) {
				continue
			}

			result, ok := agent.ToolResults[tool.ID]
			if !ok || result.IsError {
				continue
			}

			path := zedResolvePath(tool.Input.Value.Path, worktrees)
			if path == "" {
				continue
			}

			event := base
			event.recordID = "tool:" + tool.ID
			event.fileOnce = true
			event.toolName = tool.Name
			event.filePath = path
			event.isWrite = tool.Name != "read_file"

			if event.isWrite {
				event.lineChanges = genericAILineChanges(result.Output, true)
			}

			events = append(events, event)
		}
	}

	flush()

	if usage := thread.CumulativeTokenUsage; usage != nil {
		event := base
		event.recordID = "usage:" + base.sessionID
		event.input = usage.Input + usage.CacheCreation
		event.cachedInput = usage.CacheRead
		event.output = usage.Output
		event.tokensFound = true
		events = append(events, event)
	}

	return events
}

// zedFileTool reports tools that take a file path. Zed's other tools, such as
// list_directory and grep, take folders.
func zedFileTool(name string) bool {
	return name == "read_file" || name == "edit_file" || name == "write_file"
}

// zedResolvePath turns a tool path into an absolute one. Zed tool paths start
// with the name of the worktree they belong to, such as "project/src/main.rs".
func zedResolvePath(path string, worktrees []string) string {
	path = strings.TrimSpace(path)
	if path == "" || genericAIPathIsAbs(path) {
		return path
	}

	first, rest, _ := strings.Cut(filepath.ToSlash(path), "/")
	for _, worktree := range worktrees {
		if filepath.Base(worktree) == first {
			return filepath.Join(worktree, filepath.FromSlash(rest))
		}
	}

	if len(worktrees) == 1 {
		return filepath.Join(worktrees[0], filepath.FromSlash(path))
	}

	return ""
}
