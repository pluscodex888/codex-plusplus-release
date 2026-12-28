package errorregression

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// OpenExistingReadOnly opens only an existing index for an operator inspection.
// It does not migrate schemas, scan captures, create paths or start cleanup.
func OpenExistingReadOnly(root, service string) (*Store, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{root, filepath.Join(root, "cases")} {
		st, e := os.Lstat(p)
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("unsafe regression directory")
		}
	}
	path := filepath.Join(root, "index.sqlite3")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("unsafe regression database")
	}
	uri := filepath.ToSlash(path)
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: uri}).String()+"?mode=ro&_pragma=busy_timeout(3000)&_pragma=query_only(ON)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{root: root, service: service, db: db, now: time.Now}, nil
}
