// Package cardeval persists quota-normalized card evaluations without credentials or prompts.
package cardeval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Config struct {
	Models      []string `json:"models"`
	Reasoning   []string `json:"reasoning"`
	Mode        string   `json:"mode"`
	WindowSize  float64  `json:"window_size"`
	Repetitions int      `json:"repetitions"`
	Brand       string   `json:"brand"`
	Plan        string   `json:"plan"`
	PeakStart   int      `json:"peak_start"` // Minutes after midnight, Beijing time; equal values mean unconfigured.
	PeakEnd     int      `json:"peak_end"`
}

func (c Config) Validate() error {
	if c.Mode != "weekly" && c.Mode != "credits" {
		return errors.New("invalid evaluation mode")
	}
	if math.IsNaN(c.WindowSize) || math.IsInf(c.WindowSize, 0) || c.WindowSize <= 0 || (c.Mode == "weekly" && c.WindowSize > 100) || c.WindowSize > 1e9 {
		return errors.New("invalid window size")
	}
	if c.Repetitions < 1 || c.Repetitions > 100 || len(c.Models) == 0 || len(c.Models) > 100 || len(c.Reasoning) == 0 || len(c.Reasoning) > 4 {
		return errors.New("invalid evaluation sequence")
	}
	for _, values := range [][]string{c.Models, c.Reasoning} {
		seen := map[string]bool{}
		for _, value := range values {
			if value == "" || strings.TrimSpace(value) != value || seen[value] {
				return errors.New("empty or duplicate sequence item")
			}
			seen[value] = true
		}
	}
	for _, level := range c.Reasoning {
		if level != "medium" && level != "high" && level != "xhigh" && level != "max" {
			return errors.New("invalid reasoning level")
		}
	}
	if c.Brand == "" || c.Plan == "" || len(c.Brand) > 100 || len(c.Plan) > 100 {
		return errors.New("brand and plan are required")
	}
	if c.PeakStart < 0 || c.PeakStart >= 1440 || c.PeakEnd < 0 || c.PeakEnd > 1440 || c.PeakEnd < c.PeakStart {
		return errors.New("invalid Beijing peak hours")
	}
	return nil
}

type Observation struct {
	At         time.Time `json:"at"`
	WeeklyUsed float64   `json:"weekly_used"`
	ResetAt    time.Time `json:"reset_at"`
	Credits    *float64  `json:"credits,omitempty"`
	Source     string    `json:"source"`
}

type Tokens struct {
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
	Cached int64 `json:"cached"`
}

type Window struct {
	Number      int         `json:"number"`
	Model       string      `json:"model"`
	Reasoning   string      `json:"reasoning"`
	Repeat      int         `json:"repeat"`
	StartedAt   time.Time   `json:"started_at"`
	EndedAt     *time.Time  `json:"ended_at,omitempty"`
	Consumed    float64     `json:"consumed"`
	Tokens      Tokens      `json:"tokens"`
	Requests    int64       `json:"requests"`
	Failures    int64       `json:"failures"`
	Period      string      `json:"period"`
	Status      string      `json:"status"`
	Reason      string      `json:"reason,omitempty"`
	Projection  *Projection `json:"projection,omitempty"`
	LastUsageAt time.Time   `json:"last_usage_at,omitempty"`
}

type Yield struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
	Cached float64 `json:"cached"`
	Total  float64 `json:"total"`
}
type Projection struct {
	PerUnit    Yield   `json:"per_unit"`
	Weekly     *Yield  `json:"weekly,omitempty"`
	Monthly    *Yield  `json:"monthly,omitempty"`
	MonthWeeks float64 `json:"month_weeks"`
}

func project(w Window, mode string) *Projection {
	if w.Status != "complete" || w.Consumed <= 0 {
		return nil
	}
	scale := func(f float64) Yield {
		return Yield{Input: float64(w.Tokens.Input) * f, Output: float64(w.Tokens.Output) * f, Cached: float64(w.Tokens.Cached) * f, Total: float64(w.Tokens.Input+w.Tokens.Output) * f}
	}
	p := &Projection{PerUnit: scale(1 / w.Consumed), MonthWeeks: 365.25 / 12 / 7}
	if mode == "weekly" {
		weekly, monthly := scale(100/w.Consumed), scale(100/w.Consumed*p.MonthWeeks)
		p.Weekly = &weekly
		p.Monthly = &monthly
	}
	return p
}

type Run struct {
	ID              string      `json:"id"`
	CardID          string      `json:"card_id"`
	Config          Config      `json:"config"`
	Status          string      `json:"status"`
	StartedAt       time.Time   `json:"started_at"`
	EndedAt         *time.Time  `json:"ended_at,omitempty"`
	Last            Observation `json:"last"`
	Current         Window      `json:"current"`
	Windows         []Window    `json:"windows"`
	Reason          string      `json:"reason,omitempty"`
	PendingRequests int         `json:"pending_requests"`
}

type Price struct {
	Kind         string  `json:"kind,omitempty"`
	Brand        string  `json:"brand"`
	Plan         string  `json:"plan"`
	Monthly      float64 `json:"monthly"`
	Currency     string  `json:"currency"`
	CreditAmount float64 `json:"credit_amount"`
	CreditPrice  float64 `json:"credit_price"`
}

type Store struct {
	mu       sync.Mutex
	db       *sql.DB
	inFlight map[string]int
	changed  chan struct{}
	faults   map[string]string
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if filepath.VolumeName(path) != "" {
		uriPath = "/" + uriPath
	}
	u := url.URL{Scheme: "file", Path: uriPath}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS card_evaluation_runs (id TEXT PRIMARY KEY, card_id TEXT NOT NULL, status TEXT NOT NULL, data TEXT NOT NULL);
CREATE UNIQUE INDEX IF NOT EXISTS card_evaluation_active ON card_evaluation_runs(card_id) WHERE status='running';
CREATE TABLE IF NOT EXISTS card_evaluation_windows (run_id TEXT NOT NULL, number INTEGER NOT NULL, model TEXT NOT NULL, reasoning TEXT NOT NULL, input_tokens INTEGER NOT NULL, output_tokens INTEGER NOT NULL, cached_tokens INTEGER NOT NULL, consumed REAL NOT NULL, data TEXT NOT NULL, PRIMARY KEY(run_id,number));
CREATE TABLE IF NOT EXISTS card_evaluation_prices (brand TEXT NOT NULL, plan TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(brand,plan));`)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	s := &Store{db: db, inFlight: map[string]int{}, changed: make(chan struct{}), faults: map[string]string{}}
	if err = s.migratePrices(); err != nil {
		_ = db.Close()
		return nil, err
	}
	runs, err := s.Runs()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	for i := range runs {
		r := &runs[i]
		if r.Status == "running" && r.PendingRequests > 0 {
			finish(r, "invalid", "process_restarted_with_inflight_requests", time.Now().UTC())
			r.PendingRequests = 0
			if err = s.save(r); err != nil {
				_ = db.Close()
				return nil, err
			}
		}
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.db.Close()
	s.notify()
	return err
}

func (s *Store) active(card string) (*Run, error) {
	var data string
	err := s.db.QueryRow("SELECT data FROM card_evaluation_runs WHERE card_id=? AND status='running'", card).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r Run
	err = json.Unmarshal([]byte(data), &r)
	return &r, err
}

func (s *Store) Active(card string) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active(card)
}

// Begin pins the complete request to one window; observations cannot switch
// parameters until every request in the window has delivered its usage.
func (s *Store) Begin(card string) (*Run, error) {
	return s.BeginContext(context.Background(), card)
}

func (s *Store) BeginContext(ctx context.Context, card string) (*Run, error) {
	for {
		s.mu.Lock()
		r, err := s.active(card)
		if err != nil || r == nil {
			s.mu.Unlock()
			return r, err
		}
		if r.Current.Consumed < r.Config.WindowSize {
			r.PendingRequests++
			if err = s.save(r); err != nil {
				s.mu.Unlock()
				return nil, err
			}
			s.inFlight[card]++
			s.mu.Unlock()
			return r, nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (s *Store) notify() { close(s.changed); s.changed = make(chan struct{}) }

func (s *Store) PendingBoundary(card string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.active(card)
	return err == nil && r != nil && s.inFlight[card] == 0 && r.Current.Consumed >= r.Config.WindowSize
}

func (s *Store) End(card string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlight[card] > 0 {
		s.inFlight[card]--
	}
	s.notify()
	r, err := s.active(card)
	if err != nil {
		return err
	}
	if r != nil && s.faults[card] != "" {
		finish(r, "invalid", s.faults[card], time.Now().UTC())
		if err = s.save(r); err == nil {
			delete(s.faults, card)
		}
		return err
	}
	if r != nil && r.PendingRequests > 0 {
		r.PendingRequests--
		return s.save(r)
	}
	return nil
}

func (s *Store) save(r *Run) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.Exec("INSERT INTO card_evaluation_runs(id,card_id,status,data) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET status=excluded.status,data=excluded.data", r.ID, r.CardID, r.Status, string(data)); err != nil {
		return err
	}
	for _, w := range r.Windows {
		b, e := json.Marshal(w)
		if e != nil {
			return e
		}
		if _, err = tx.Exec("INSERT INTO card_evaluation_windows(run_id,number,model,reasoning,input_tokens,output_tokens,cached_tokens,consumed,data) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(run_id,number) DO UPDATE SET input_tokens=excluded.input_tokens,output_tokens=excluded.output_tokens,cached_tokens=excluded.cached_tokens,consumed=excluded.consumed,data=excluded.data", r.ID, w.Number, w.Model, w.Reasoning, w.Tokens.Input, w.Tokens.Output, w.Tokens.Cached, w.Consumed, string(b)); err != nil {
			return err
		}
	}
	err = tx.Commit()
	if err == nil {
		s.notify()
	}
	return err
}

func newWindow(c Config, number int, now time.Time) Window {
	combination := (number - 1) / c.Repetitions
	return Window{Number: number, Model: c.Models[combination/len(c.Reasoning)], Reasoning: c.Reasoning[combination%len(c.Reasoning)], Repeat: (number-1)%c.Repetitions + 1, StartedAt: now, Status: "running", Period: period(c, now)}
}

func period(c Config, at time.Time) string {
	if c.PeakStart == c.PeakEnd {
		return "unclassified"
	}
	t := at.In(time.FixedZone("Asia/Shanghai", 8*3600))
	minutes := t.Hour()*60 + t.Minute()
	if t.Weekday() != time.Saturday && t.Weekday() != time.Sunday && minutes >= c.PeakStart && minutes < c.PeakEnd {
		return "peak"
	}
	return "off_peak"
}

func intervalPeriod(c Config, start, end time.Time) string {
	initial := period(c, start)
	if initial == "unclassified" {
		return initial
	}
	if end.Sub(start) > 7*24*time.Hour {
		return "mixed"
	}
	local := start.In(time.FixedZone("Asia/Shanghai", 8*3600))
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, local.Location())
	for !day.After(end) {
		for _, minutes := range []int{0, c.PeakStart, c.PeakEnd} {
			point := day.Add(time.Duration(minutes) * time.Minute)
			if !point.Before(start) && !point.After(end) && period(c, point) != initial {
				return "mixed"
			}
		}
		day = day.AddDate(0, 0, 1)
	}
	if period(c, end) != initial {
		return "mixed"
	}
	return initial
}

func validObservation(o Observation, now time.Time) bool {
	if o.Credits != nil && (*o.Credits < 0 || math.IsNaN(*o.Credits) || math.IsInf(*o.Credits, 0)) {
		return false
	}
	return !o.At.IsZero() && !o.At.After(now.Add(time.Minute)) && now.Sub(o.At) <= 10*time.Minute && o.Source != "" && !math.IsNaN(o.WeeklyUsed) && o.WeeklyUsed >= 0 && o.WeeklyUsed <= 100
}

func (s *Store) Start(card string, c Config, o Observation, now time.Time) (*Run, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if !validObservation(o, now) {
		return nil, errors.New("fresh official quota observation required")
	}
	if c.Mode == "credits" && (o.WeeklyUsed < 100 || o.Credits == nil || *o.Credits <= 0 || math.IsNaN(*o.Credits) || math.IsInf(*o.Credits, 0)) {
		return nil, errors.New("credit evaluation requires exhausted weekly quota and a positive known balance")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.active(card)
	if err != nil {
		return nil, err
	}
	if old != nil {
		return nil, errors.New("card already evaluating")
	}
	if s.inFlight[card] > 0 {
		return nil, errors.New("previous evaluation still has in-flight requests")
	}
	r := &Run{ID: fmt.Sprintf("%d-%s", now.UnixNano(), card), CardID: card, Config: c, Status: "running", StartedAt: now, Last: o, Current: newWindow(c, 1, now), Windows: []Window{}}
	return r, s.save(r)
}

func finish(r *Run, status, reason string, now time.Time) {
	r.Current.Status, r.Current.Reason, r.Current.EndedAt = status, reason, &now
	r.Current.Projection = project(r.Current, r.Config.Mode)
	r.Windows = append(r.Windows, r.Current)
	if status != "complete" {
		r.Status, r.Reason, r.EndedAt = "stopped", reason, &now
		return
	}
	if r.Current.Number == len(r.Config.Models)*len(r.Config.Reasoning)*r.Config.Repetitions {
		r.Status, r.EndedAt = "complete", &now
		return
	}
	r.Current = newWindow(r.Config, r.Current.Number+1, now)
}

func (s *Store) Stop(card string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.active(card)
	if err != nil || r == nil {
		return err
	}
	finish(r, "partial", "operator_stopped", now)
	return s.save(r)
}

// Record assigns usage to the request's original window. Late arrivals invalidate
// that window instead of contaminating a later model/reasoning combination.
func (s *Store) Record(card, runID string, number int, tokens Tokens, failed bool, at time.Time) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		if err != nil {
			s.faults[card] = "usage_persistence_failed"
		}
	}()
	var raw string
	if err := s.db.QueryRow("SELECT data FROM card_evaluation_runs WHERE id=? AND card_id=?", runID, card).Scan(&raw); err != nil {
		return err
	}
	var r Run
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return err
	}
	w := &r.Current
	if r.Current.Number != number {
		w = nil
		for i := range r.Windows {
			if r.Windows[i].Number == number {
				w = &r.Windows[i]
				break
			}
		}
		if w == nil {
			return errors.New("evaluation window not found")
		}
		w.Status, w.Reason = "invalid", "late_usage_crossed_window"
	}
	if tokens.Input < 0 || tokens.Output < 0 || tokens.Cached < 0 {
		return errors.New("invalid token usage")
	}
	w.Tokens.Input += tokens.Input
	w.Tokens.Output += tokens.Output
	w.Tokens.Cached += tokens.Cached
	w.Requests++
	if at.After(w.LastUsageAt) {
		w.LastUsageAt = at
	}
	if failed {
		w.Failures++
	}
	w.Period = intervalPeriod(r.Config, w.StartedAt, at)
	w.Projection = project(*w, r.Config.Mode)
	if w == &r.Current && r.Status != "running" && len(r.Windows) > 0 {
		r.Windows[len(r.Windows)-1] = *w
	}
	return s.save(&r)
}

// Observe consumes monotonic official observations. Resets and top-ups close
// an incomplete window without manufacturing consumed quota or token yield.
func (s *Store) Observe(card string, o Observation) (*Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.active(card)
	if err != nil || r == nil {
		return r, err
	}
	if !o.At.After(r.Last.At) {
		return r, nil
	}
	if !validObservation(o, o.At) {
		return nil, errors.New("invalid quota observation")
	}
	delta := o.WeeklyUsed - r.Last.WeeklyUsed
	reset := o.ResetAt.After(r.Last.ResetAt.Add(time.Minute)) && !r.Last.ResetAt.IsZero()
	if r.Config.Mode == "credits" {
		if o.Credits == nil || r.Last.Credits == nil {
			return r, nil
		}
		delta = *r.Last.Credits - *o.Credits
		reset = delta < 0 || o.WeeklyUsed < 100
	}
	if reset && r.Config.Mode == "weekly" && r.Last.WeeklyUsed == 100 {
		delta = o.WeeklyUsed
		reset = false
	}
	if reset || delta < 0 {
		finish(r, "partial", "quota_reset_or_credit_topup", o.At)
		r.Last = o
		return r, s.save(r)
	}
	r.Current.Consumed += delta
	r.Last = o
	if r.Current.Consumed >= r.Config.WindowSize && r.Current.Requests == 0 && s.inFlight[card] == 0 {
		finish(r, "invalid", "quota_consumed_without_recorded_requests", o.At)
		return r, s.save(r)
	}
	r.Current.Period = intervalPeriod(r.Config, r.Current.StartedAt, o.At)
	if r.Current.Consumed >= r.Config.WindowSize && r.Current.Requests > 0 && s.inFlight[card] == 0 && !o.At.Before(r.Current.LastUsageAt) {
		finish(r, "complete", "", o.At)
	}
	if r.Status == "running" && r.Config.Mode == "credits" && o.Credits != nil && *o.Credits == 0 && s.inFlight[card] == 0 {
		finish(r, "partial", "remaining_credits_exhausted", o.At)
	}
	return r, s.save(r)
}

func (s *Store) Runs() ([]Run, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query("SELECT data FROM card_evaluation_runs ORDER BY rowid DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var data string
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		var r Run
		if err = json.Unmarshal([]byte(data), &r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SetPrice(p Price) error {
	if p.Kind != "" && p.Currency != "CNY" {
		return errors.New("new evaluation prices must use CNY")
	}
	if p.Kind == "" { // Compatibility with the previous management client.
		p.Kind = "weekly"
	}
	if p.Kind != "weekly" && p.Kind != "credits" {
		return errors.New("invalid price kind")
	}
	if strings.TrimSpace(p.Brand) == "" || (p.Kind == "weekly" && strings.TrimSpace(p.Plan) == "") || strings.TrimSpace(p.Currency) == "" || len(p.Currency) > 12 {
		return errors.New("brand, plan and currency required")
	}
	if p.Kind == "credits" && (p.CreditAmount <= 0 || p.Monthly != 0) {
		return errors.New("positive credit amount required; monthly pricing is independent")
	}
	if p.Kind == "weekly" {
		if p.CreditAmount != 0 || p.CreditPrice != 0 {
			return errors.New("save subscription and credit prices separately; refresh the management page")
		}
	}
	for _, n := range []float64{p.Monthly, p.CreditAmount, p.CreditPrice} {
		if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
			return errors.New("invalid price")
		}
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.db.Exec("INSERT INTO card_evaluation_prices_v2(kind,brand,plan,data) VALUES(?,?,?,?) ON CONFLICT(kind,brand,plan) DO UPDATE SET data=excluded.data", p.Kind, p.Brand, p.Plan, string(b))
	return err
}

func (s *Store) Prices() ([]Price, error) {
	return s.prices("weekly")
}

func (s *Store) CreditPrices() ([]Price, error) {
	return s.prices("credits")
}

func (s *Store) prices(kind string) ([]Price, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query("SELECT data FROM card_evaluation_prices_v2 WHERE kind=? ORDER BY brand,plan", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Price{}
	for rows.Next() {
		var b string
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var p Price
		if err = json.Unmarshal([]byte(b), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
