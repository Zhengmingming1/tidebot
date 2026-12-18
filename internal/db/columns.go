package db

import (
	"database/sql"
	"fmt"
	"strings"
)

func tableColumns(db *sql.DB, table string) (map[string]bool, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := make(map[string]bool)
	for rows.Next() {
		var (
			cid     int
			name    string
			typ     string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = true
	}
	return cols, rows.Err()
}

func ensureColumns(db *sql.DB, table string, defs [][2]string, errPrefix string) error {
	existing, err := tableColumns(db, table)
	if err != nil {
		return fmt.Errorf("%s: %w", errPrefix, err)
	}
	for _, d := range defs {
		if existing[strings.ToLower(d[0])] {
			continue
		}
		if _, err := db.Exec("ALTER TABLE " + table + " ADD COLUMN " + d[1]); err != nil {
			msg := strings.ToLower(err.Error())
			if strings.Contains(msg, "duplicate column") {
				continue
			}
			return fmt.Errorf("%s: %w", errPrefix, err)
		}
	}
	return nil
}

// EnsurePhase1Columns adds columns introduced after phase 0 without failing on re-run.
func EnsurePhase1Columns(db *sql.DB) error {
	return ensureColumns(db, "runs", [][2]string{
		{"task_version_id", "task_version_id TEXT"},
		{"has_next_run_items", "has_next_run_items INTEGER NOT NULL DEFAULT 0"},
	}, "ensure column")
}

// EnsurePhase1bColumns adds cost/auth related columns idempotently.
func EnsurePhase1bColumns(db *sql.DB) error {
	if err := ensureColumns(db, "runs", [][2]string{
		{"cost_bucket", "cost_bucket TEXT NOT NULL DEFAULT 'production'"},
		{"paused_by_budget", "paused_by_budget INTEGER NOT NULL DEFAULT 0"},
	}, "ensure phase1b column"); err != nil {
		return err
	}
	return ensureColumns(db, "users", [][2]string{
		// Last accepted TOTP time step: a code (or an older one) is accepted once.
		{"totp_last_step", "totp_last_step INTEGER NOT NULL DEFAULT 0"},
	}, "ensure phase1b column")
}
