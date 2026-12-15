//go:build (!freebsd && !openbsd && !netbsd && !dragonfly) || (freebsd && (amd64 || arm64)) || (openbsd && (amd64 || arm64))

package ai

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hackclub/hackatime-cli/pkg/heartbeat"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZedParseThread(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("WAKATIME_HOME", t.TempDir())

	dbPath := zedDBPath(home)
	require.NoError(t, os.MkdirAll(filepath.Dir(dbPath), 0o755))

	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })

	_, err = db.Exec(`CREATE TABLE threads (
		id TEXT PRIMARY KEY, summary TEXT NOT NULL, updated_at TEXT NOT NULL,
		data_type TEXT NOT NULL, data BLOB NOT NULL
	)`)
	require.NoError(t, err)

	project := filepath.Join(home, "project")
	mainFile := filepath.Join(project, "main.py")
	otherFile := filepath.Join(project, "other.py")

	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, encoder.Close()) })

	// Zed stores each thread as zstd-compressed JSON and rewrites the whole row
	// as the thread grows. Tool paths start with the worktree's folder name.
	user := func(id, text string) any {
		return map[string]any{"User": map[string]any{"id": id, "content": []any{map[string]any{"Text": text}}}}
	}
	write := func(id, name, path, diff string) any {
		return map[string]any{"Agent": map[string]any{
			"content": []any{map[string]any{"ToolUse": map[string]any{
				"id": id, "name": name, "input": map[string]any{"type": "json", "value": map[string]any{"path": path}},
			}}},
			"tool_results": map[string]any{id: map[string]any{
				"tool_use_id": id, "tool_name": name, "is_error": false, "output": map[string]any{"diff": diff},
			}},
		}}
	}
	save := func(updatedAt string, messages []any, input, output int) {
		thread, err := json.Marshal(map[string]any{
			"title": "Done.", "messages": messages,
			"cumulative_token_usage": map[string]any{"input_tokens": input, "output_tokens": output},
			"model":                  map[string]any{"provider": "Mock", "model": "mock-model"},
			"initial_project_snapshot": map[string]any{
				"worktree_snapshots": []any{map[string]any{"worktree_path": project}},
			},
			"version": "0.3.0",
		})
		require.NoError(t, err)

		_, err = db.Exec(`INSERT OR REPLACE INTO threads VALUES (?, ?, ?, ?, ?)`,
			"thread-1", "Done.", updatedAt, "zstd", encoder.EncodeAll(thread, nil))
		require.NoError(t, err)
	}

	type activity struct {
		files         map[string]int
		prompts       []int
		input, output int64
	}

	parse := func() activity {
		got, err := Zed{After: time.Date(2026, 6, 14, 11, 0, 0, 0, time.UTC)}.Parse(t.Context())
		require.NoError(t, err)

		result := activity{files: map[string]int{}}

		for _, h := range got {
			result.input += h.AIInputTokens
			result.output += h.AIOutputTokens

			if h.AIPromptLength > 0 {
				result.prompts = append(result.prompts, h.AIPromptLength)
			}

			if h.EntityType == heartbeat.FileType && h.IsWrite != nil && *h.IsWrite && h.AILineChanges != nil {
				result.files[filepath.FromSlash(h.Entity)] += *h.AILineChanges
			}
		}

		return result
	}

	first := []any{
		user("u1", "Add main.py"),
		write("call-1", "write_file", "project/main.py", "@@ -0,0 +1,2 @@\n+a = 1\n+b = 2\n"),
	}
	save("2026-06-14T12:00:05Z", first, 120, 30)

	got := parse()
	assert.Equal(t, map[string]int{mainFile: 2}, got.files)
	assert.Equal(t, []int{len("Add main.py")}, got.prompts)
	assert.Equal(t, int64(120), got.input)
	assert.Equal(t, int64(30), got.output)

	second := append(slices.Clone(first),
		user("u2", "Now other"),
		write("call-2", "edit_file", "project/other.py", "@@ -1 +1 @@\n-x\n+y\n"),
	)
	save("2026-06-14T12:10:00Z", second, 320, 70)

	// Only the new prompt, its edit and the growth in the thread's tokens are new.
	got = parse()
	assert.Equal(t, map[string]int{otherFile: 2}, got.files)
	assert.Equal(t, []int{len("Now other")}, got.prompts)
	assert.Equal(t, int64(200), got.input)
	assert.Equal(t, int64(40), got.output)
}
