package db

import (
	"errors"
	"sync"
	"testing"
)

func activeAdmins(t *testing.T, d *DB) int {
	t.Helper()
	var n int
	if err := d.QueryRow("SELECT COUNT(*) FROM users WHERE COALESCE(NULLIF(role, ''), 'admin') = 'admin' AND disabled = 0").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLastAdminGuard(t *testing.T) {
	d := open(t)
	for _, u := range []string{"a", "b"} {
		if err := d.CreateUser(u, "old", "admin", ""); err != nil {
			t.Fatal(err)
		}
	}
	demote := []Field{{"role", "viewer"}, {"password_hash", "new"}}
	if err := d.UpdateUserFields("b", demote...); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"demote":        d.UpdateUserFields("a", demote...),
		"disable":       d.UpdateUserFields("a", Field{"disabled", 1}, Field{"password_hash", "new"}),
		"disable, bool": d.UpdateUserFields("a", Field{"disabled", true}),
		"delete":        d.DeleteUser("a"),
	} {
		if !errors.Is(err, ErrLastAdmin) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if u, _ := d.UserByName("a"); u.Str("password_hash") != "old" || u.Str("role") != "admin" {
		t.Fatalf("a refused write changed the account: %v", u)
	}
	// Các ghi khác của Quản trị cuối cùng vẫn được.
	if err := d.UpdateUserFields("a", Field{"password_hash", "x"}, Field{"role", "admin"}, Field{"disabled", 0}); err != nil {
		t.Fatal(err)
	}
	// Quản trị bị khoá không tính; vai trò trống (database cũ) là Quản trị.
	d.Exec("UPDATE users SET role = 'admin', disabled = 1 WHERE username = 'b'")
	if err := d.DeleteUser("a"); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("a disabled administrator was counted: %v", err)
	}
	d.Exec("UPDATE users SET role = '', disabled = 0 WHERE username = 'b'")
	if err := d.DeleteUser("a"); err != nil {
		t.Fatal(err)
	}
	if err := d.UpdateUserFields("b", Field{"role", "viewer"}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("empty role: %v", err)
	}
	if err := d.UpdateUserFields("gone", Field{"role", "viewer"}); !errors.Is(err, ErrNoUser) {
		t.Fatalf("missing account: %v", err)
	}
	if err := d.DeleteUser("gone"); !errors.Is(err, ErrNoUser) {
		t.Fatalf("deleting a missing account: %v", err)
	}
}

func TestLastAdminRace(t *testing.T) {
	d := open(t)
	writes := []func(string) error{
		func(u string) error { return d.UpdateUserFields(u, Field{"role", "viewer"}) },
		func(u string) error { return d.UpdateUserFields(u, Field{"disabled", 1}) },
		d.DeleteUser,
	}
	names := []string{"a", "b", "c"}
	for round := 0; round < 90; round++ {
		d.Exec("DELETE FROM users")
		for _, u := range names {
			if err := d.CreateUser(u, "x", "admin", ""); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		for i, u := range names {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := writes[(round+i)%3](u); err != nil && !errors.Is(err, ErrLastAdmin) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if n := activeAdmins(t, d); n != 1 {
			t.Fatalf("round %d: %d administrators left", round, n)
		}
	}
}
