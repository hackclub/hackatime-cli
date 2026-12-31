package ai

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexParse_ExcludeOriginatorAndReenable(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("WAKATIME_WSL", "off")

	dir := filepath.Join(home, ".codex", "sessions", "2026", "05", "27")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "sdk-session.jsonl")
	transcript := `{"timestamp":"2026-05-27T12:00:00Z","type":"session_meta","payload":{"id":"sdk-session","originator":"codex_python_sdk","cwd":"/workspace/research","cli_version":"0.173.0","source":"vscode"}}` + "\n" +
		`{"timestamp":"2026-05-27T12:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Research gravitational lensing"}}` + "\n" +
		`{"timestamp":"2026-05-27T12:00:02Z","type":"event_msg","payload":{"type":"agent_message","message":"Gravitational lensing is caused by mass curving spacetime."}}` + "\n"
	require.NoError(t, os.WriteFile(path, []byte(transcript), 0o600))
	info, err := os.Stat(path)
	require.NoError(t, err)

	checkpoint := &parserCheckpoint{
		Sessions: map[string]*sessionCheckpoint{
			"sdk-session": {Cutoff: time.Date(2026, 5, 28, 0, 0, 0, 0, time.UTC)},
		},
		Sources: map[string]checkpointSource{
			path: {Size: info.Size(), Modified: info.ModTime()},
		},
	}
	parser := Codex{
		After:                   time.Time{},
		ExcludeCodexOriginators: []string{" Codex_Python_SDK "},
		checkpoint:              checkpoint,
	}

	got, err := parser.Parse(ctx)
	require.NoError(t, err)
	assert.Empty(t, got, "excluded SDK transcript must not produce AI-coding heartbeats")
	assert.Empty(t, checkpoint.Sources, "excluded transcript must not remain checkpointed")
	assert.NotContains(t, checkpoint.Sessions, "sdk-session", "excluded session cutoff must be invalidated")

	parser.ExcludeCodexOriginators = nil
	got, err = parser.Parse(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, got, "removing the exclusion must allow the transcript to be parsed again")
}

func TestCodexParse_ExcludeOriginatorDoesNotMatchOtherOriginators(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("WAKATIME_WSL", "off")

	dir := filepath.Join(home, ".codex", "sessions", "2026", "05", "27")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path := filepath.Join(dir, "vscode-session.jsonl")
	transcript := `{"timestamp":"2026-05-27T12:00:00Z","type":"session_meta","payload":{"id":"vscode-session","originator":"codex_vscode","cwd":"/workspace/project","cli_version":"0.173.0","source":"vscode"}}` + "\n" +
		`{"timestamp":"2026-05-27T12:00:01Z","type":"event_msg","payload":{"type":"user_message","message":"Please inspect this project"}}` + "\n" +
		`{"timestamp":"2026-05-27T12:00:02Z","type":"event_msg","payload":{"type":"agent_message","message":"I will inspect the project files."}}` + "\n"
	require.NoError(t, os.WriteFile(path, []byte(transcript), 0o600))

	parser := Codex{
		After:                   time.Time{},
		ExcludeCodexOriginators: []string{"codex_python_sdk"},
	}
	got, err := parser.Parse(ctx)
	require.NoError(t, err)
	assert.NotEmpty(t, got, "a different Codex originator must remain tracked")
}
