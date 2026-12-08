package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// MachineLocalTables are the registrations of external secret stores. They
// stay on each machine (a KeePass path differs per machine, a Bitwarden
// server is signed in to per machine): a live pull does not mirror them,
// and a restart-time sync restore puts this machine's rows into the staged
// store with CarryMachineTables.
var MachineLocalTables = []string{"keepass_databases", "bitwarden_servers", "infisical_servers"}

// CarryMachineTables replaces the machine-local tables of the store file at
// dstPath (a snapshot about to be staged) with this store's rows. Only the
// columns both sides have are copied; a table the snapshot lacks is left
// for its migration to create (empty).
func (d *DB) CarryMachineTables(dstPath string) error {
	dst, err := sql.Open("sqlite", dstPath+"?_pragma=foreign_keys(0)&_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("carry: open snapshot: %w", err)
	}
	defer dst.Close()
	dst.SetMaxOpenConns(1)
	tx, err := dst.Begin()
	if err != nil {
		return fmt.Errorf("carry: begin: %w", err)
	}
	defer tx.Rollback()
	for _, t := range MachineLocalTables {
		// A failed lookup must stop the staging, not pass for "no such
		// table" and leave the snapshot's rows in place.
		here, err := hasTable(d.conn, t)
		if err != nil {
			return fmt.Errorf("carry: %s here: %w", t, err)
		}
		there, err := hasTable(tx, t)
		if err != nil {
			return fmt.Errorf("carry: %s in the snapshot: %w", t, err)
		}
		if !here || !there {
			continue
		}
		cols, err := sharedColumns(d.conn, tx, t)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM " + t); err != nil {
			return fmt.Errorf("carry: clear %s: %w", t, err)
		}
		if err := carryRows(d.conn, tx, t, cols); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func sharedColumns(a *sql.DB, b *sql.Tx, table string) ([]string, error) {
	ac, err := tableColumns(a, table)
	if err != nil {
		return nil, err
	}
	bc, err := txTableColumns(b, table)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, c := range bc {
		in[c] = true
	}
	var out []string
	for _, c := range ac {
		if in[c] {
			out = append(out, c)
		}
	}
	return out, nil
}

func carryRows(src *sql.DB, tx *sql.Tx, table string, cols []string) error {
	if len(cols) == 0 {
		return nil
	}
	list := strings.Join(cols, ", ")
	rows, err := src.Query("SELECT " + list + " FROM " + table)
	if err != nil {
		return fmt.Errorf("carry: read %s: %w", table, err)
	}
	defer rows.Close()
	ins := "INSERT INTO " + table + " (" + list + ") VALUES (" + strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", ") + ")"
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("carry: scan %s: %w", table, err)
		}
		if _, err := tx.Exec(ins, vals...); err != nil {
			return fmt.Errorf("carry: write %s: %w", table, err)
		}
	}
	return rows.Err()
}

func hasTable(q interface {
	QueryRow(string, ...any) *sql.Row
}, name string) (bool, error) {
	var n int
	if err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}
