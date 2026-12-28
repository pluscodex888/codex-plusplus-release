package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExactRepositoryCredential(t *testing.T) {
	root := t.TempDir()
	token := filepath.Join(root, "token")
	config := filepath.Join(root, "config.json")
	require.NoError(t, os.WriteFile(token, []byte("test-only-token\r\n"), 0600))
	raw, err := json.Marshal(configuration{Schema: "team.git.credentials.v1", Repositories: []repository{{Protocol: "https", Host: "private.example.test", Path: "owner/project.git", Username: "automation", TokenFile: token}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, raw, 0600))
	for _, tc := range []struct {
		name, input, want string
		reject            bool
	}{
		{"exact", "protocol=https\nhost=private.example.test\npath=owner/project.git\n\n", "username=automation\npassword=test-only-token\n\n", false},
		{"crlf", "protocol=https\r\nhost=private.example.test\r\npath=owner/project.git\r\nusername=automation\r\n\r\n", "username=automation\npassword=test-only-token\n\n", false},
		{"other repository", "protocol=https\nhost=private.example.test\npath=owner/other.git\n", "", false},
		{"other host", "protocol=https\nhost=attacker.example.test\npath=owner/project.git\n", "", false},
		{"no path", "protocol=https\nhost=private.example.test\n", "", false},
		{"http", "protocol=http\nhost=private.example.test\npath=owner/project.git\n", "", false},
		{"other user", "protocol=https\nhost=private.example.test\npath=owner/project.git\nusername=another\n", "", false},
		{"duplicate field", "protocol=https\nhost=private.example.test\nhost=attacker.example.test\npath=owner/project.git\n", "", true},
		{"unknown field", "protocol=https\nhost=private.example.test\npath=owner/project.git\ntoken_file=/tmp/other\n", "", true},
		{"oversize", strings.Repeat("x", 8193), "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := run([]string{"get"}, config, strings.NewReader(tc.input), &out)
			if tc.reject {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, out.String())
		})
	}
	for _, operation := range []string{"store", "erase"} {
		var out bytes.Buffer
		require.NoError(t, run([]string{operation}, filepath.Join(root, "missing"), strings.NewReader("password=must-not-be-stored\n"), &out))
		require.Empty(t, out.String())
	}
	actual, err := os.ReadFile(token)
	require.NoError(t, err)
	require.Equal(t, []byte("test-only-token\r\n"), actual)
}

func TestCredentialConfigurationAndSecretBoundaries(t *testing.T) {
	root := t.TempDir()
	token := filepath.Join(root, "token")
	config := filepath.Join(root, "config.json")
	input := "protocol=https\nhost=private.example.test\npath=owner/project.git\n"
	entry := repository{Protocol: "https", Host: "private.example.test", Path: "owner/project.git", Username: "automation", TokenFile: token}
	valid := configuration{Schema: "team.git.credentials.v1", Repositories: []repository{entry}}
	raw, err := json.Marshal(valid)
	require.NoError(t, err)
	for _, body := range [][]byte{
		[]byte(`{"schema":"team.git.credentials.v1","schema":"team.git.credentials.v1","repositories":[]}`),
		[]byte(`{"schema":"team.git.credentials.v1","repositories":[],"unknown":true}`),
		append(append([]byte{}, raw...), []byte(` {}`)...),
	} {
		require.NoError(t, os.WriteFile(config, body, 0600))
		var out bytes.Buffer
		require.Error(t, run([]string{"get"}, config, strings.NewReader(input), &out))
		require.Empty(t, out.String())
	}
	require.NoError(t, os.WriteFile(config, raw, 0600))
	for _, secret := range []string{"", "safe\npassword=injected", "safe\x00value", strings.Repeat("x", 8193)} {
		require.NoError(t, os.WriteFile(token, []byte(secret), 0600))
		var out bytes.Buffer
		require.Error(t, run([]string{"get"}, config, strings.NewReader(input), &out))
		require.Empty(t, out.String())
	}
	var out bytes.Buffer
	require.Error(t, run([]string{"get"}, "relative.json", strings.NewReader(input), &out))
	require.Empty(t, out.String())
	require.NoError(t, os.WriteFile(token, []byte("test-token"), 0600))
	link := filepath.Join(root, "linked-token")
	if err = os.Symlink(token, link); err == nil {
		valid.Repositories[0].TokenFile = link
		body, e := json.Marshal(valid)
		require.NoError(t, e)
		require.NoError(t, os.WriteFile(config, body, 0600))
		require.Error(t, run([]string{"get"}, config, strings.NewReader(input), &out))
		require.Empty(t, out.String())
	} else {
		t.Log("symlink creation unavailable; symlink rejection not exercised on this platform")
	}
}

func TestCredentialPrivateFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix file permissions require Unix runtime")
	}
	file := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(file, []byte("test-only-token"), 0644))
	_, err := privateFile(file, 8192)
	require.Error(t, err)
	require.NoError(t, os.Chmod(file, 0600))
	body, err := privateFile(file, 8192)
	require.NoError(t, err)
	require.Equal(t, []byte("test-only-token"), body)
}
