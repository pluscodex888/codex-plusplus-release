package model

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The meter is private to one synchronous transaction. It adds no SQL calls
// and does not render or retain SQL, arguments, user history, or credentials.
type poolStageSQLTiming struct {
	logger.Interface
	count   int
	total   time.Duration
	longest time.Duration
}

func (m *poolStageSQLTiming) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	elapsed := time.Since(begin)
	m.count++
	m.total += elapsed
	if elapsed > m.longest {
		m.longest = elapsed
	}
	m.Interface.Trace(ctx, begin, query, err)
}

// GORM's statement traces do not include transaction begin/commit. Their
// difference from wall time identifies waits outside the individual queries,
// without incorrectly attributing those waits to the HTTP connection pool.
func timedPoolStageTransaction(requestID, operation string, work func(*gorm.DB) error) error {
	meter := &poolStageSQLTiming{Interface: DB.Logger}
	started := time.Now()
	var workStarted, workFinished time.Time
	err := DB.Session(&gorm.Session{Logger: meter}).Transaction(func(tx *gorm.DB) error {
		workStarted = time.Now()
		defer func() { workFinished = time.Now() }()
		return work(tx)
	})
	elapsed := time.Since(started)
	if elapsed >= 50*time.Millisecond {
		outside := elapsed - meter.total
		if outside < 0 {
			outside = 0
		}
		begin, finish, workOutsideSQL := elapsed, time.Duration(0), time.Duration(0)
		if !workStarted.IsZero() {
			begin, finish = workStarted.Sub(started), time.Since(workFinished)
			workOutsideSQL = workFinished.Sub(workStarted) - meter.total
			if workOutsideSQL < 0 {
				workOutsideSQL = 0
			}
		}
		common.SysLog(fmt.Sprintf("pool_billing_transaction_timing request_id=%q operation=%s elapsed_ms=%.3f sql_ms=%.3f outside_sql_ms=%.3f query_count=%d longest_sql_ms=%.3f begin_ms=%.3f transaction_end_ms=%.3f work_outside_sql_ms=%.3f success=%t",
			requestID, operation, float64(elapsed)/float64(time.Millisecond), float64(meter.total)/float64(time.Millisecond),
			float64(outside)/float64(time.Millisecond), meter.count, float64(meter.longest)/float64(time.Millisecond),
			float64(begin)/float64(time.Millisecond), float64(finish)/float64(time.Millisecond), float64(workOutsideSQL)/float64(time.Millisecond), err == nil))
	}
	return err
}
