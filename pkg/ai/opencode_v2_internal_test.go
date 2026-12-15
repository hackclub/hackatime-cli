//go:build (!freebsd && !openbsd && !netbsd && !dragonfly) || (freebsd && (amd64 || arm64)) || (openbsd && (amd64 || arm64))

package ai

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/hackclub/hackatime-cli/pkg/heartbeat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenCodeV2Tools(t *testing.T) {
	// Output shapes from packages/core/src/tool/{write,edit,apply-patch}.ts
	// at anomalyco/opencode commit 0f549842ee746e400b1f72516b0b2e292e267e2c.
	for _, tt := range []struct {
		name, tool, input, structured, file string
		changes                             int
		deleted                             bool
	}{
		{"new write", "write", `{"path":"new.go","content":"one\ntwo"}`,
			`{"operation":"write","target":"/project/new.go","resource":"new.go","existed":false}`,
			"new.go", 2, false},
		{"existing write", "write", `{"path":"existing.go","content":"one\ntwo"}`,
			`{"operation":"write","target":"/project/existing.go","resource":"existing.go","existed":true}`,
			"existing.go", 0, false},
		{"edit all occurrences", "edit", `{"path":"edited.go","oldString":"one","newString":"one\ntwo"}`,
			`{"files":[{"file":"edited.go","status":"modified","additions":6,"deletions":3}],"replacements":3}`,
			"edited.go", 3, false},
		{"edit input fallback", "edit", `{"path":"fallback.go","oldString":"one","newString":"one\ntwo"}`,
			`{}`, "fallback.go", 1, false},
		{"write input fallback", "write", `{"path":"fallback.go","content":"one"}`,
			`{}`, "fallback.go", 1, false},
		{"patch deletion", "apply_patch", `{"patchText":"*** Begin Patch\n*** Delete File: gone.go\n*** End Patch"}`,
			`{"applied":[{"type":"delete","resource":"gone.go","target":"/project/gone.go"}],` +
				`"files":[{"file":"gone.go","status":"deleted","additions":0,"deletions":8}]}`,
			"gone.go", -8, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			raw := `{"agent":"build","model":{"id":"test-model","providerID":"test"},"content":[` +
				`{"id":"call-1","type":"tool","name":"` + tt.tool + `","time":{"created":1000},` +
				`"state":{"status":"completed","input":` + tt.input + `,"structured":` + tt.structured +
				`,"content":[]}}]}`
			message, ok := openCodeV2Message("msg-1", "session", "assistant", 1000, raw)
			require.True(t, ok)

			hh := (OpenCode{}).sessionHeartbeats(openCodeSessionInfo{ID: "session", Directory: "/project"},
				[]openCodeMessageWithParts{message})
			require.Len(t, hh, 2)
			assert.Equal(t, heartbeat.FileType, hh[1].EntityType)
			assert.Equal(t, "/project/"+tt.file, filepath.ToSlash(hh[1].Entity))
			assert.Equal(t, &tt.changes, hh[1].AILineChanges)
			assert.Equal(t, tt.deleted, hh[1].IsUnsavedEntity)
		})
	}
}

func TestOpenCodeV2PatchTool(t *testing.T) {
	// OpenCode 2.4 gives GPT models a "patch" tool instead of apply_patch. Its
	// per-file counts are in metadata.files, keyed by file and status.
	raw := `{"agent":"build","model":{"id":"gpt-5.1-codex","providerID":"mock"},"content":[` +
		`{"id":"call-1","type":"tool","name":"patch","executed":false,"state":{"status":"completed",` +
		`"input":{"patchText":"*** Begin Patch\n*** Delete File: gone.py\n*** End Patch"},` +
		`"content":[{"type":"text","text":"Success. Updated the following files:\nM maths.py\nA added.py\nD gone.py"}],` +
		`"metadata":{"files":[` +
		`{"file":"maths.py","patch":"","status":"modified","additions":4,"deletions":1},` +
		`{"file":"added.py","patch":"","status":"added","additions":2,"deletions":0},` +
		`{"file":"gone.py","patch":"","status":"deleted","additions":0,"deletions":3}],"truncated":false}}}]}`
	message, ok := openCodeV2Message("msg-1", "session", "assistant", 1000, raw)
	require.True(t, ok)

	hh := (OpenCode{}).sessionHeartbeats(openCodeSessionInfo{ID: "session", Directory: "/project"},
		[]openCodeMessageWithParts{message})
	require.Len(t, hh, 4)

	for i, want := range []struct {
		file    string
		changes int
		deleted bool
	}{{"maths.py", 3, false}, {"added.py", 2, false}, {"gone.py", -3, true}} {
		h := hh[i+1]
		assert.Equal(t, heartbeat.FileType, h.EntityType)
		assert.Equal(t, "/project/"+want.file, filepath.ToSlash(h.Entity))
		assert.Equal(t, &want.changes, h.AILineChanges)
		assert.Equal(t, want.deleted, h.IsUnsavedEntity)
	}
}

func TestOpenCodeV2WriteOutput(t *testing.T) {
	// OpenCode 2.4 write results carry no exists flag or structured output.
	// The text says "Wrote" for an existing file and "Created" for a new one.
	for _, tt := range []struct {
		output  string
		changes int
	}{
		{"Wrote file successfully: notes.txt", 0},
		{"Created file successfully: notes.txt", 3},
	} {
		t.Run(tt.output, func(t *testing.T) {
			raw := `{"agent":"build","model":{"id":"mock-model","providerID":"mock"},"content":[` +
				`{"id":"call-1","type":"tool","name":"write","executed":false,"state":{"status":"completed",` +
				`"input":{"path":"notes.txt","content":"one\ntwo\nthree"},` +
				`"content":[{"type":"text","text":"` + tt.output + `"}],"metadata":{"truncated":false}}}]}`
			message, ok := openCodeV2Message("msg-1", "session", "assistant", 1000, raw)
			require.True(t, ok)

			hh := (OpenCode{}).sessionHeartbeats(openCodeSessionInfo{ID: "session", Directory: "/project"},
				[]openCodeMessageWithParts{message})
			require.Len(t, hh, 2)
			assert.Equal(t, "/project/notes.txt", filepath.ToSlash(hh[1].Entity))
			assert.Equal(t, &tt.changes, hh[1].AILineChanges)
		})
	}
}

func TestOpenCodeV2SharedSessionTable(t *testing.T) {
	home := updateTestHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	db := updateDB(t, dbPath)
	updateSQL(t, db, updateFixture(t, "opencodemixedgenerations-1.txt"))

	// A migrated session's frozen legacy message must not reappear when its
	// v2 messages are all older than the cutoff. Legacy-only sessions still work.
	updateSQL(t, db, `UPDATE message SET time_created = 1800000003000`)

	hh, err := (OpenCode{After: time.UnixMilli(1800000003000)}).parseSQLiteDB(context.Background(), dbPath)
	require.NoError(t, err)
	require.Len(t, hh, 1)
	assert.Equal(t, "OpenCode legacy", hh[0].Entity)
	assert.EqualValues(t, 7, hh[0].AIInputTokens)

	// V2 parsing must also work with no legacy message/part tables at all.
	updateSQL(t, db, `DROP TABLE message; DROP TABLE part;`)
	updateSQL(t, db, `INSERT INTO session_message VALUES
 ('prompt','child','user',3,1800000003000,?),
 ('bad','child','assistant',4,1800000004000,'{broken')`,
		`{"text":"Fix it","files":[],"agents":[],"time":{"created":1800000003000}}`)

	hh, err = (OpenCode{}).Parse(context.Background())
	require.NoError(t, err)
	require.Len(t, hh, 4)
	totals := updateTotals(hh)
	assert.EqualValues(t, 125, totals.input)
	assert.EqualValues(t, 17, totals.output)
	assert.Equal(t, 6, totals.prompt)

	for _, h := range hh {
		assert.Contains(t, h.UserAgent, "opencode-cli/2")
	}
}

func TestOpenCodeV2RenamedSessionTable(t *testing.T) {
	// OpenCode 2.0.18 renamed the sessions table to session_v2; parsing must
	// fall back to it when the legacy "session" table is absent.
	home := updateTestHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	db := updateDB(t, dbPath)
	updateSQL(t, db, `CREATE TABLE session_v2(
  id TEXT PRIMARY KEY, directory TEXT, version TEXT, parent_id TEXT, time_archived INTEGER);
CREATE TABLE session_message(
  id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
  time_created INTEGER, time_updated INTEGER, data TEXT);
INSERT INTO session_v2 VALUES ('ses_v2', '/project', '2.0.18', NULL, NULL);
INSERT INTO session_message VALUES
 ('user-1', 'ses_v2', 'user', 1, 1800000000000, NULL,
  '{"text":"Fix it","time":{"created":1800000000000}}'),
 ('assistant-1', 'ses_v2', 'assistant', 2, 1800000001000, NULL,
  '{"agent":"build","time":{"created":1800000001000},
    "model":{"id":"claude-4","providerID":"anthropic"},
    "tokens":{"input":100,"output":10,"reasoning":2,"cache":{"read":4,"write":5}},
    "content":[{"id":"tool-1","type":"tool","name":"write",
      "time":{"created":1800000001000,"completed":1800000001001},
      "state":{"status":"completed","input":{"path":"main.go","content":"hello"},
        "structured":{"operation":"write","target":"/project/main.go","resource":"main.go","existed":false},
        "content":[]}}]}')`)

	hh, err := (OpenCode{}).Parse(context.Background())
	require.NoError(t, err)
	require.Len(t, hh, 3)

	assert.Equal(t, "OpenCode ses_v2", hh[0].Entity)
	assert.Equal(t, "OpenCode ses_v2", hh[1].Entity)
	assert.Equal(t, heartbeat.FileType, hh[2].EntityType)
	assert.Equal(t, "/project/main.go", filepath.ToSlash(hh[2].Entity))
	assert.Equal(t, heartbeat.PointerTo(1), hh[2].AILineChanges)
	assert.Contains(t, hh[2].UserAgent, "opencode-cli/2.0.18")
}

func TestOpenCodeV2SessionPartTable(t *testing.T) {
	// OpenCode 2.4 leaves session_message.content empty and stores each part
	// as its own session_part row, ordered by ordinal.
	home := updateTestHome(t)
	dbPath := filepath.Join(home, ".local", "share", "opencode", "opencode.db")
	db := updateDB(t, dbPath)
	updateSQL(t, db, `CREATE TABLE session_v2(
  id TEXT PRIMARY KEY, directory TEXT, version TEXT, parent_id TEXT, time_archived INTEGER);
CREATE TABLE session_message(
  id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
  time_created INTEGER, time_updated INTEGER, data TEXT);
CREATE TABLE session_part(
  message_id TEXT NOT NULL, session_id TEXT NOT NULL, ordinal INTEGER NOT NULL, type TEXT NOT NULL,
  call_id TEXT, time_created INTEGER NOT NULL, time_updated INTEGER NOT NULL, data TEXT NOT NULL,
  PRIMARY KEY(message_id, ordinal));
INSERT INTO session_v2 VALUES ('ses_24', '/project', '2.4.1', NULL, NULL);
INSERT INTO session_message VALUES
 ('user-1', 'ses_24', 'user', 4, 1800000000000, 1800000000000,
  '{"time":{"created":1800000000000},"text":"make stats","files":[]}'),
 ('assistant-1', 'ses_24', 'assistant', 7, 1800000001000, 1800000001100,
  '{"time":{"created":1800000001000,"completed":1800000001090},"agent":"build",
    "model":{"id":"mock-model","providerID":"mock"},
    "tokens":{"input":10,"output":10,"reasoning":0,"cache":{"read":0,"write":0}},
    "content":[]}'),
 ('assistant-2', 'ses_24', 'assistant', 9, 1800000002000, 1800000002100,
  '{"time":{"created":1800000002000,"completed":1800000002090},"agent":"build",
    "model":{"id":"mock-model","providerID":"mock"},
    "tokens":{"input":10,"output":10,"reasoning":0,"cache":{"read":0,"write":0}},
    "content":[]}');
INSERT INTO session_part VALUES
 ('assistant-1', 'ses_24', 0, 'tool', 'call_1', 1800000001010, 1800000001020,
  '{"type":"tool","id":"call_1","name":"write","executed":false,
    "state":{"status":"completed","input":{"path":"stats.py","content":"x = 1\ny = 2"},
      "content":[{"type":"text","text":"Created file successfully: stats.py"}],
      "metadata":{"truncated":false}},
    "time":{"created":1800000001010,"ran":1800000001015,"completed":1800000001020}}'),
 ('assistant-2', 'ses_24', 0, 'text', NULL, 1800000002010, 1800000002010,
  '{"type":"text","text":"Done."}')`)

	hh, err := (OpenCode{}).Parse(context.Background())
	require.NoError(t, err)

	var files Heartbeats

	for _, h := range hh {
		if h.EntityType == heartbeat.FileType {
			files = append(files, h)
		}
	}

	require.Len(t, files, 1)
	assert.Equal(t, "/project/stats.py", filepath.ToSlash(files[0].Entity))
	assert.Equal(t, heartbeat.PointerTo(2), files[0].AILineChanges)
	assert.Contains(t, files[0].UserAgent, "opencode-cli/2.4.1")
}

func TestOpenCodeV2Compaction(t *testing.T) {
	// Compaction records are summaries, not assistant responses with usage.
	raw := `{"reason":"auto","summary":"Earlier work","recent":"Latest work","time":{"created":1000}}`
	require.True(t, json.Valid([]byte(raw)))
	_, ok := openCodeV2Message("compact", "session", "compaction", 1000, raw)
	assert.False(t, ok)
}

func TestOpenCodeV2SkipsLegacyFiles(t *testing.T) {
	home := updateTestHome(t)
	root := filepath.Join(home, ".local", "share", "opencode")
	db := updateDB(t, filepath.Join(root, "opencode.db"))
	updateSQL(t, db, updateFixture(t, "opencodemixedgenerations-1.txt"))
	updateWrite(t, filepath.Join(root, "storage", "session", "project", "migrated.json"),
		`{"id":"migrated","directory":"/project"}`)
	updateWrite(t, filepath.Join(root, "storage", "message", "migrated", "old.json"),
		`{"id":"old","sessionID":"migrated","role":"assistant","time":{"created":1800000000000},`+
			`"tokens":{"input":999,"output":999}}`)

	hh, err := (OpenCode{}).Parse(context.Background())
	require.NoError(t, err)
	assert.EqualValues(t, 132, updateTotals(hh).input)
	assert.EqualValues(t, 20, updateTotals(hh).output)
}

func TestOpenCodeV2MultiplePatchFilesNativePaths(t *testing.T) {
	cwd := t.TempDir()
	external := filepath.Join(t.TempDir(), "external.go")
	structured := mustJSON(t, map[string]any{
		"files": []map[string]any{
			{"file": "nested/new.go", "status": "added", "additions": 3, "deletions": 0},
			{"file": filepath.ToSlash(external), "status": "modified", "additions": 4, "deletions": 2},
			{"file": "gone.go", "status": "deleted", "additions": 0, "deletions": 5},
		},
	})
	hh := (OpenCode{}).toolHeartbeats("2", "model", "session", cwd, time.UnixMilli(1000), openCodePart{
		Type: "tool", Tool: "apply_patch", State: &openCodeToolState{
			Status: "completed", Structured: json.RawMessage(structured),
		},
	})
	require.Len(t, hh, 3)
	assert.Equal(t, filepath.ToSlash(filepath.Join(cwd, "nested", "new.go")), filepath.ToSlash(hh[0].Entity))
	assert.Equal(t, filepath.ToSlash(external), filepath.ToSlash(hh[1].Entity))
	assert.Equal(t, filepath.ToSlash(filepath.Join(cwd, "gone.go")), filepath.ToSlash(hh[2].Entity))
	assert.Equal(t, heartbeat.PointerTo(3), hh[0].AILineChanges)
	assert.Equal(t, heartbeat.PointerTo(2), hh[1].AILineChanges)
	assert.Equal(t, heartbeat.PointerTo(-5), hh[2].AILineChanges)
	assert.True(t, hh[2].IsUnsavedEntity)
}

func TestOpenCodeApplyPatchMove(t *testing.T) {
	// OpenCode 1.x keeps the old path in filePath and the new one in movePath.
	// The old file no longer exists, so the heartbeat must go to movePath.
	metadata := mustJSON(t, map[string]any{
		"files": []map[string]any{{
			"filePath": "/project/maths.py", "relativePath": "calc.py", "type": "move",
			"additions": 4, "deletions": 0, "movePath": "/project/calc.py",
		}},
	})
	hh := (OpenCode{}).toolHeartbeats("1.19.6", "model", "session", "/project", time.UnixMilli(1000), openCodePart{
		Type: "tool", Tool: "apply_patch", State: &openCodeToolState{
			Status: "completed", Metadata: json.RawMessage(metadata),
		},
	})
	require.Len(t, hh, 1)
	assert.Equal(t, "/project/calc.py", filepath.ToSlash(hh[0].Entity))
	assert.Equal(t, heartbeat.PointerTo(4), hh[0].AILineChanges)
	assert.False(t, hh[0].IsUnsavedEntity)
}

func TestOpenCodeV2UnsuccessfulTools(t *testing.T) {
	for _, status := range []string{"pending", "running", "error"} {
		t.Run(status, func(t *testing.T) {
			input := `{"path":"main.go","content":"hello"}`
			if status == "pending" {
				input = `""`
			}

			raw := `{"content":[{"type":"tool","name":"write","state":{"status":"` + status +
				`","input":` + input + `,"structured":{},"content":[],` +
				`"error":{"type":"unknown","message":"failed"}}}]}`
			message, ok := openCodeV2Message("msg", "session", "assistant", 1000, raw)
			require.True(t, ok)

			hh := (OpenCode{}).sessionHeartbeats(openCodeSessionInfo{ID: "session", Directory: t.TempDir()},
				[]openCodeMessageWithParts{message})
			require.Len(t, hh, 1)
			assert.Equal(t, heartbeat.AppType, hh[0].EntityType)
		})
	}
}
