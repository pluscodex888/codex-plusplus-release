// team-git-credential is an operator-configured, exact-repository Git helper.
// Secrets are emitted only to Git's credential protocol on stdout.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type repository struct {
	Protocol  string `json:"protocol"`
	Host      string `json:"host"`
	Path      string `json:"path"`
	Username  string `json:"username"`
	TokenFile string `json:"token_file"`
}
type configuration struct {
	Schema       string       `json:"schema"`
	Repositories []repository `json:"repositories"`
}

func privateFile(name string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return nil, errors.New("invalid file")
	}
	for current := name; ; current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("invalid file")
		}
		if current == name && (!info.Mode().IsRegular() || info.Size() > limit || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errors.New("invalid file")
		}
		if filepath.Dir(current) == current {
			break
		}
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, errors.New("unavailable file")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("invalid file")
	}
	return body, nil
}

// Reject duplicate JSON keys before decoding the small operator configuration.
func uniqueJSON(d *json.Decoder) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return err
			}
			s, ok := key.(string)
			if !ok || seen[s] {
				return errors.New("duplicate key")
			}
			seen[s] = true
			if err = uniqueJSON(d); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err = uniqueJSON(d); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON")
	}
	_, err = d.Token()
	return err
}

func safeValue(s string) bool { return s != "" && !strings.ContainsAny(s, "\r\n\x00") }
func run(args []string, configPath string, input io.Reader, output io.Writer) error {
	if len(args) != 1 {
		return errors.New("invalid operation")
	}
	if args[0] == "store" || args[0] == "erase" {
		return nil
	}
	if args[0] != "get" {
		return errors.New("invalid operation")
	}
	body, err := io.ReadAll(io.LimitReader(input, 8193))
	if err != nil || len(body) > 8192 {
		return errors.New("invalid request")
	}
	request := map[string]string{}
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !safeValue(value) {
			return errors.New("invalid request")
		}
		if _, exists := request[key]; exists {
			return errors.New("invalid request")
		}
		if key != "protocol" && key != "host" && key != "path" && key != "username" {
			return errors.New("invalid request")
		}
		request[key] = value
	}
	if request["protocol"] != "https" || request["host"] == "" || request["path"] == "" {
		return nil
	}
	raw, err := privateFile(configPath, 64<<10)
	if err != nil {
		return err
	}
	if err = uniqueJSON(json.NewDecoder(bytes.NewReader(raw))); err != nil {
		return errors.New("invalid config")
	}
	var config configuration
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&config) != nil || config.Schema != "team.git.credentials.v1" || len(config.Repositories) > 100 || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid config")
	}
	seen := map[string]bool{}
	var matched *repository
	for i := range config.Repositories {
		r := &config.Repositories[i]
		u, e := url.Parse("https://" + r.Host + "/" + r.Path)
		identity := r.Host + "/" + r.Path
		if e != nil || r.Protocol != "https" || u.User != nil || u.Host != r.Host || u.RawQuery != "" || u.Fragment != "" || u.Path != "/"+r.Path || !safeValue(r.Host) || !safeValue(r.Path) || strings.HasPrefix(r.Path, "/") || !safeValue(r.Username) || seen[identity] {
			return errors.New("invalid config")
		}
		seen[identity] = true
		if r.Host == request["host"] && r.Path == request["path"] && (request["username"] == "" || r.Username == request["username"]) {
			matched = r
		}
	}
	if matched == nil {
		return nil
	}
	secret, err := privateFile(matched.TokenFile, 8192)
	if err != nil {
		return err
	}
	defer func() {
		for i := range secret {
			secret[i] = 0
		}
	}()
	value := strings.TrimSuffix(strings.TrimSuffix(string(secret), "\n"), "\r")
	if !safeValue(value) {
		return errors.New("invalid credential")
	}
	_, err = fmt.Fprintf(output, "username=%s\npassword=%s\n\n", matched.Username, value)
	return err
}

func main() {
	if err := run(os.Args[1:], os.Getenv("TEAM_PROJECT_GIT_CREDENTIAL_FILE"), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "team_git_credential_unavailable")
		os.Exit(1)
	}
}
