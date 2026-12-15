//go:build (!freebsd && !openbsd && !netbsd && !dragonfly) || (freebsd && (amd64 || arm64)) || (openbsd && (amd64 || arm64))

package ai

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hackclub/hackatime-cli/pkg/heartbeat"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestZedParseZstdThread(t *testing.T) {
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

	file := filepath.Join(home, "project", "main.py")
	content := "a = 1\nb = 2\n"
	thread, err := json.Marshal(map[string]any{
		"title": "Add main",
		"messages": []any{
			map[string]any{"User": map[string]any{"id": "user-1", "content": []any{map[string]any{"Text": "Add main.py"}}}},
			map[string]any{"Agent": map[string]any{
				"content": []any{map[string]any{"ToolUse": map[string]any{
					"id": "call-1", "name": "write_file",
					"input": map[string]any{"type": "json", "value": map[string]any{"path": file, "content": content}},
				}}},
				"tool_results": map[string]any{"call-1": map[string]any{
					"tool_use_id": "call-1", "tool_name": "write_file", "is_error": false,
					"output": map[string]any{"input_path": file, "new_text": content, "old_text": ""},
				}},
			}},
		},
		"updated_at":             "2026-06-14T12:00:05Z",
		"cumulative_token_usage": map[string]any{"input_tokens": 120, "output_tokens": 30},
		"model":                  map[string]any{"provider": "Mock", "model": "mock-model"},
		"version":                "0.3.0",
	})
	require.NoError(t, err)

	// Zed stores each thread as zstd-compressed JSON and records that in data_type.
	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)

	compressed := encoder.EncodeAll(thread, nil)
	require.NoError(t, encoder.Close())

	_, err = db.Exec(`INSERT INTO threads VALUES (?, ?, ?, ?, ?)`,
		"thread-1", "Add main", "2026-06-14T12:00:05Z", "zstd", compressed)
	require.NoError(t, err)

	got, err := Zed{After: time.Date(2026, 6, 14, 11, 0, 0, 0, time.UTC)}.Parse(t.Context())
	require.NoError(t, err)

	var (
		wrote         bool
		input, output int64
	)

	for _, h := range got {
		input += h.AIInputTokens
		output += h.AIOutputTokens

		sameFile := filepath.ToSlash(h.Entity) == filepath.ToSlash(file)
		if h.EntityType == heartbeat.FileType && sameFile && h.IsWrite != nil && *h.IsWrite {
			wrote = true
		}
	}

	assert.True(t, wrote, "expected a write heartbeat for %s in %#v", file, got)
	assert.Equal(t, int64(120), input)
	assert.Equal(t, int64(30), output)
}
