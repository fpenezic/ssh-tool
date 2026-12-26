package dbx

import (
	"errors"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestLoginRefused(t *testing.T) {
	for msg, want := range map[string]bool{
		`FATAL: password authentication failed for user "ops" (SQLSTATE 28P01)`:            true,
		"Error 1045 (28000): Access denied for user 'ops'@'192.0.2.1'":                     true,
		"ORA-01017: invalid username/password; logon denied":                               true,
		"mssql: login error: Login failed for user 'ops'.":                                 true,
		"WRONGPASS invalid username-password pair or user is disabled.":                    true,
		"dial tcp 192.0.2.1:5432: connect: connection refused":                             false,
		"read tcp 127.0.0.1:401->192.0.2.1:5432: i/o timeout":                              false,
		"FATAL: the database system is starting up (SQLSTATE 57P03)":                       false,
		"Error 3118 (HY000): Access denied for user 'ops'@'192.0.2.1'. Account is locked.": true,
		"Error 1040 (HY000): Too many connections":                                         false,
	} {
		if got := LoginRefused(errors.New(msg)); got != want {
			t.Errorf("%s: %v", msg, got)
		}
	}
	if LoginRefused(nil) {
		t.Error("nil")
	}
}

// The text the engines make of the driver's error is what the check sees.
func TestLoginRefusedAsReported(t *testing.T) {
	for _, n := range []uint16{1045, 3118} {
		if err := myErr(&mysql.MySQLError{Number: n, SQLState: [5]byte{'2', '8', '0', '0', '0'}, Message: "Access denied"}); !LoginRefused(err) {
			t.Error(err)
		}
	}
	for _, body := range []string{"Unauthorized", "", `{"error":{"type":"security_exception","reason":"missing credentials"}}`} {
		if err := osError(&osResp{status: 401, body: []byte(body)}); !LoginRefused(err) {
			t.Error(err)
		}
	}
	if err := osError(&osResp{status: 404, body: []byte("no such index")}); LoginRefused(err) {
		t.Error(err)
	}
}
