package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hackclub/hackatime-cli/pkg/exitcode"
	"github.com/hackclub/hackatime-cli/pkg/heartbeat"
	"github.com/hackclub/hackatime-cli/pkg/offline"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseConfigFiles_XDG(t *testing.T) {
	tests := map[string]struct {
		LegacyFile bool
		Contents   string
		Directory  bool
		Expected   string
	}{
		"xdg config": {
			Expected: "xdg-key",
		},
		"legacy takes precedence": {
			LegacyFile: true,
			Contents:   "[settings]\napi_key = legacy-key\n",
			Expected:   "legacy-key",
		},
		"empty legacy takes precedence": {
			LegacyFile: true,
		},
		"legacy read error": {
			Directory: true,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			xdgHome := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("WAKATIME_HOME", "")
			t.Setenv("XDG_CONFIG_HOME", xdgHome)

			xdgFile := filepath.Join(xdgHome, "wakatime", "wakatime.cfg")
			require.NoError(t, os.MkdirAll(filepath.Dir(xdgFile), 0700))
			require.NoError(t, os.WriteFile(xdgFile, []byte("[settings]\napi_key = xdg-key\n"), 0600))

			legacy := filepath.Join(home, ".wakatime.cfg")
			if test.LegacyFile {
				require.NoError(t, os.WriteFile(legacy, []byte(test.Contents), 0600))
			}

			if test.Directory {
				require.NoError(t, os.Mkdir(legacy, 0700))
			}

			v := viper.New()

			err := parseConfigFiles(t.Context(), v)
			if test.Directory {
				require.ErrorContains(t, err, "failed to load configuration file")
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, test.Expected, v.GetString("settings.api_key"))
		})
	}
}

func TestRunE_UnreadableConfig_QueuesFullUserAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("WAKATIME_HOME", "")
	t.Setenv("WAKATIME_API_KEY", "")

	require.NoError(t, os.Mkdir(filepath.Join(home, ".wakatime.cfg"), 0700))

	queueFile := filepath.Join(t.TempDir(), "offline.bdb")
	plugin := "micro/2.0.15 micro-hackatime/1.0.0"

	v := viper.New()
	v.Set("entity", "run.go")
	v.Set("offline-queue-file", queueFile)
	v.Set("plugin", plugin)

	require.Equal(t, exitcode.Err{Code: exitcode.ErrConfigFileParse}, RunE(nil, v))

	queued, err := offline.ReadHeartbeats(t.Context(), queueFile, 10)
	require.NoError(t, err)

	require.Len(t, queued, 1)
	assert.Equal(t, heartbeat.UserAgent(t.Context(), plugin), queued[0].UserAgent)
}
