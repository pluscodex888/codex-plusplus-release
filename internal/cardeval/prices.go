package cardeval

import "encoding/json"

// migratePrices preserves every legacy subscription and plan-scoped credit price.
// New credit prices can use an empty plan to apply to all cards of a brand.
// The transactional marker prevents a restart from restoring obsolete values.
func (s *Store) migratePrices() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS card_evaluation_prices_v2 (kind TEXT NOT NULL, brand TEXT NOT NULL, plan TEXT NOT NULL, data TEXT NOT NULL, PRIMARY KEY(kind,brand,plan));
CREATE TABLE IF NOT EXISTS card_evaluation_migrations (name TEXT PRIMARY KEY);`); err != nil {
		return err
	}
	var migrated int
	if err = tx.QueryRow("SELECT COUNT(*) FROM card_evaluation_migrations WHERE name='independent-prices-v2'").Scan(&migrated); err != nil {
		return err
	}
	if migrated != 0 {
		return tx.Commit()
	}
	rows, err := tx.Query("SELECT data FROM card_evaluation_prices ORDER BY brand,plan")
	if err != nil {
		return err
	}
	var legacy []Price
	for rows.Next() {
		var data string
		var p Price
		if err = rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal([]byte(data), &p); err != nil {
			rows.Close()
			return err
		}
		legacy = append(legacy, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, p := range legacy {
		monthly := p
		monthly.Kind, monthly.CreditAmount, monthly.CreditPrice = "weekly", 0, 0
		values := []Price{monthly}
		if p.CreditAmount > 0 {
			p.Kind, p.Monthly = "credits", 0
			values = append(values, p)
		}
		for _, value := range values {
			data, marshalErr := json.Marshal(value)
			if marshalErr != nil {
				return marshalErr
			}
			if _, err = tx.Exec("INSERT INTO card_evaluation_prices_v2(kind,brand,plan,data) VALUES(?,?,?,?)", value.Kind, value.Brand, value.Plan, string(data)); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("INSERT INTO card_evaluation_migrations(name) VALUES('independent-prices-v2')"); err != nil {
		return err
	}
	return tx.Commit()
}
