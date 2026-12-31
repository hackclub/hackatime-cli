//go:build (!freebsd && !openbsd && !netbsd && !dragonfly) || (freebsd && (amd64 || arm64)) || (openbsd && (amd64 || arm64))

package ai

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hackclub/hackatime-cli/pkg/heartbeat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAntigravityDesktopWorkspaceFromConversationSummaries(t *testing.T) {
	home := updateTestHome(t)
	appRoot := filepath.Join(home, ".gemini", "antigravity")
	transcriptWorkspace := filepath.Join(home, "SwanOS")
	sqliteWorkspace := filepath.Join(home, "EmotionLLM")
	fileURI := func(path string) string {
		return "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/")
	}

	// Antigravity Desktop writes neither last_conversations.json nor history.jsonl.
	summaries := updateDB(t, filepath.Join(appRoot, "conversation_summaries.db"))
	updateSQL(t, summaries, `CREATE TABLE conversation_summaries(
		conversation_id TEXT PRIMARY KEY, title TEXT, workspace_uris TEXT NOT NULL, project_id TEXT)`)
	updateSQL(t, summaries, `INSERT INTO conversation_summaries VALUES
		('transcript-session', 'a', ?, 'outside-of-project'),
		('sqlite-session', 'b', ?, 'outside-of-project'),
		('scratch-session', 'c', '', 'outside-of-project')`,
		`["`+fileURI(transcriptWorkspace)+`"]`, `["`+fileURI(sqliteWorkspace)+`"]`)

	for _, session := range []string{"transcript-session", "scratch-session", "unindexed-session"} {
		logs := filepath.Join(appRoot, "brain", session, ".system_generated", "logs")
		require.NoError(t, os.MkdirAll(logs, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(logs, "transcript.jsonl"), []byte(
			`{"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE",`+
				`"created_at":"2026-12-23T10:00:00Z","content":"fix the scheduler"}`+"\n"), 0o600))
	}

	db := updateDB(t, filepath.Join(appRoot, "conversations", "sqlite-session.db"))
	updateSQL(t, db, `CREATE TABLE gen_metadata(idx INTEGER,data BLOB)`)

	usage := append(updateProtoInt(2, 100), updateProtoInt(3, 20)...)
	chat := append(updateProtoBytes(4, usage), updateProtoBytes(19, []byte("gemini-3"))...)
	chat = append(chat, updateProtoBytes(9, updateProtoBytes(4, []byte("2026-12-23T10:05:00Z")))...)
	updateSQL(t, db, `INSERT INTO gen_metadata VALUES(1,?)`, updateProtoBytes(1, chat))

	hh, err := Gemini{}.parseAntigravity(t.Context())
	require.NoError(t, err)

	projects := map[string]string{}

	for _, h := range hh {
		if h.EntityType == heartbeat.AppType {
			projects[h.AISession] = h.ProjectPathOverride
		}
	}

	assert.Equal(t, map[string]string{
		"transcript-session": transcriptWorkspace,
		"sqlite-session":     sqliteWorkspace,
		"scratch-session":    "",
		"unindexed-session":  "",
	}, projects)
}

func TestAntigravitySQLiteModifiedAfter(t *testing.T) {
	cutoff := time.Date(2026, 9, 20, 10, 0, 0, 0, time.UTC)

	for _, product := range antigravityProductDirs() {
		for _, directory := range []string{"conversations", "implicit"} {
			t.Run(product.appDir+"/"+directory, func(t *testing.T) {
				for _, tc := range []struct {
					name     string
					after    time.Time
					modified time.Time
					wal      bool
					wantRead bool
				}{
					{"historical", cutoff, cutoff.Add(-time.Hour), false, false},
					{"recent", cutoff, cutoff.Add(time.Hour), false, true},
					{"at cutoff", cutoff, cutoff, false, true},
					{"no cutoff", time.Time{}, cutoff.Add(-time.Hour), false, true},
					{"recent WAL", cutoff, cutoff.Add(-time.Hour), true, true},
				} {
					t.Run(tc.name, func(t *testing.T) {
						home := updateTestHome(t)
						path := filepath.Join(home, ".gemini", product.appDir, directory, "one.db")

						db := updateDB(t, path)
						if tc.wal {
							updateSQL(t, db, `PRAGMA journal_mode = WAL`)
						}

						updateSQL(t, db, `CREATE TABLE gen_metadata(idx INTEGER, data BLOB)`)
						updateSQL(t, db, `INSERT INTO gen_metadata VALUES(1, ?)`, strings.Repeat("x", 2048))

						if !tc.wal {
							require.NoError(t, db.Close())
						}

						require.NoError(t, os.Chtimes(path, tc.modified, tc.modified))

						if tc.wal {
							recent := cutoff.Add(time.Hour)
							require.NoError(t, os.Chtimes(path+"-wal", recent, recent))
						}

						// Leave only 1 KiB to prove historical payloads never consume the shared budget.
						budget := &aiSQLiteBudget{bytes: aiSQLiteByteLimit - 1024}
						ctx := context.WithValue(t.Context(), aiSQLiteBudgetKey{}, budget)

						_, err := (Gemini{After: tc.after}).antigravitySQLite(ctx, home)
						if tc.wantRead {
							require.ErrorContains(t, err, "sqlite parsing exceeded byte budget")
						} else {
							require.NoError(t, err)
							assert.EqualValues(t, aiSQLiteByteLimit-1024, budget.bytes)
						}
					})
				}
			})
		}
	}
}
