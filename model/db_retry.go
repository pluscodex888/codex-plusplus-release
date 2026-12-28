package model

import (
	"errors"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
)

const databaseWriteMaxAttempts = 5

// sqlStateError is implemented by PostgreSQL driver errors without coupling
// the model package to a specific PostgreSQL driver version.
type sqlStateError interface {
	SQLState() string
}

// isRetryableDatabaseWriteError only accepts errors for which the database
// guarantees that the failed statement/transaction did not commit. Ambiguous
// network errors must never be retried here.
func isRetryableDatabaseWriteError(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1213 || mysqlErr.Number == 1205
	}
	var stateErr sqlStateError
	if errors.As(err, &stateErr) {
		switch stateErr.SQLState() {
		case "40001", "40P01":
			return true
		}
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "database is busy")
}

func withDatabaseWriteRetry(fn func() error) error {
	var err error
	for attempt := 0; attempt < databaseWriteMaxAttempts; attempt++ {
		err = fn()
		if err == nil || !isRetryableDatabaseWriteError(err) {
			return err
		}
		if attempt+1 < databaseWriteMaxAttempts {
			time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
		}
	}
	return err
}
