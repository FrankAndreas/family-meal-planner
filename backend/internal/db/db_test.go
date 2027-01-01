package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-meal-planner/backend/internal/db"
)

func url(dir string) string { return "sqlite:///" + filepath.Join(dir, "data", "meals.db") }

// opened is an empty database in a folder that does not exist yet.
func opened(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(url(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// migrated is a database after db.Setup.
func migrated(t *testing.T) *sql.DB {
	t.Helper()
	conn := opened(t)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// person adds a parent of this name.
func person(t *testing.T, conn *sql.DB, name string) {
	t.Helper()
	exec(t, conn, `INSERT INTO users (name, name_key, role, is_active, created_at)
		VALUES (?, ?, 'PARENT', 1, '2026-12-14 10:00:00.000000')`, name, strings.ToLower(name))
}

func count(t *testing.T, conn *sql.DB, table string) (n int) {
	t.Helper()
	if err := conn.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// normalised is the schema in the format of schema_0013.sql: "type|name|tbl_name|sql" per row of
// sqlite_master (no sqlite_% internals), sorted by type and name, whitespace collapsed, then the version. The
// file was written from a database Alembic had made: it is what existing databases have.
func normalised(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT type, name, tbl_name, sql FROM sqlite_master
		WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct{ typ, name, line string }
	var all []row
	for rows.Next() {
		var typ, name, tbl, stmt string
		if err := rows.Scan(&typ, &name, &tbl, &stmt); err != nil {
			t.Fatal(err)
		}
		all = append(all, row{typ, name, fmt.Sprintf("%s|%s|%s|%s", typ, name, tbl, strings.Join(strings.Fields(stmt), " "))})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].typ != all[j].typ {
			return all[i].typ < all[j].typ
		}
		return all[i].name < all[j].name
	})
	var out strings.Builder
	for _, r := range all {
		out.WriteString(r.line + "\n")
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return out.String() + "alembic_version|" + version + "\n"
}

// test_fresh_database_upgrades_to_head
func TestFreshDatabaseUpgradesToHead(t *testing.T) {
	conn := migrated(t)
	for _, table := range []string{"users", "settings", "alembic_version"} {
		var name string
		if err := conn.QueryRow("SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name); err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil || version != "0013" {
		t.Errorf("version = %q, %v; want 0013", version, err)
	}
}

// A fresh database has the settings row of the defaults (test_start_creates_the_schema_and_the_settings).
func TestSetupAddsTheSettingsRow(t *testing.T) {
	conn := migrated(t)
	var size, week int
	var staples string
	if err := conn.QueryRow("SELECT family_size, week_start, staples FROM settings WHERE id = 1").Scan(&size, &week, &staples); err != nil {
		t.Fatal(err)
	}
	// The staples as Python's json.dumps wrote them
	if want := `["Salz", "Pfeffer", "\u00d6l", "Wasser", "Zucker", "Mehl", "Bouillon"]`; size != 4 || week != 5 || staples != want {
		t.Errorf("settings = %d, %d, %s; want 4, 5, %s", size, week, staples, want)
	}
	// A database that has lost the row gets it back, one that has it is left alone
	exec(t, conn, "UPDATE settings SET family_size = 6")
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	exec(t, conn, "DELETE FROM settings")
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if n := count(t, conn, "settings"); n != 1 {
		t.Errorf("%d settings rows, want 1", n)
	}
}

func TestSetupKeepsTheSettingsItHas(t *testing.T) {
	conn := migrated(t)
	exec(t, conn, "UPDATE settings SET family_size = 6")
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	var size int
	if err := conn.QueryRow("SELECT family_size FROM settings").Scan(&size); err != nil || size != 6 {
		t.Errorf("family_size = %d, %v; want 6", size, err)
	}
}

// test_setup_is_idempotent
func TestSetupIsIdempotent(t *testing.T) {
	conn := migrated(t)
	if err := db.Setup(conn); err != nil { // a second start must not fail
		t.Fatal(err)
	}
	if n := count(t, conn, "settings"); n != 1 {
		t.Errorf("%d settings rows after the second start, want 1", n)
	}
}

// test_constraints_are_named: named constraints, so later batch migrations on SQLite can drop or change them. Every
// UNIQUE of a table comes after "CONSTRAINT <name>".
func TestConstraintsAreNamed(t *testing.T) {
	conn := migrated(t)
	rows, err := conn.Query("SELECT name, sql FROM sqlite_master WHERE type = 'table' AND sql IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	unique, named := regexp.MustCompile(`\bUNIQUE\b`), regexp.MustCompile(`\bCONSTRAINT\s+\w+\s+UNIQUE\b`)
	tables, uniques := 0, 0
	for rows.Next() {
		var name, stmt string
		if err := rows.Scan(&name, &stmt); err != nil {
			t.Fatal(err)
		}
		tables++
		uniques += len(unique.FindAllString(stmt, -1))
		if all, some := len(unique.FindAllString(stmt, -1)), len(named.FindAllString(stmt, -1)); all != some {
			t.Errorf("%s: %d unique constraints, %d of them named", name, all, some)
		}
	}
	if tables < 10 || uniques < 3 {
		t.Errorf("only %d tables and %d unique constraints seen", tables, uniques)
	}
}

// Another version is refused, and named.
func TestSetupRefusesOtherVersions(t *testing.T) {
	for _, version := range []string{"0012", "0014"} {
		conn := migrated(t)
		exec(t, conn, "UPDATE alembic_version SET version_num = ?", version)
		err := db.Setup(conn)
		if err == nil || !strings.Contains(err.Error(), version) {
			t.Errorf("Setup at %s = %v, want an error naming it", version, err)
		}
	}
	// No version at all, or a table of another app
	conn := opened(t)
	exec(t, conn, "CREATE TABLE things (id INTEGER)")
	if err := db.Setup(conn); err == nil {
		t.Error("Setup took a database without alembic_version")
	}
}

// The database Go makes is the one Alembic makes.
func TestFreshSchemaMatchesAlembic(t *testing.T) {
	want, err := os.ReadFile("schema_0013.sql")
	if err != nil {
		t.Fatal(err)
	}
	conn := migrated(t)
	// What this backend has added since (added.sql)
	exec(t, conn, "DROP TABLE shopping_names")
	if got := normalised(t, conn); got != string(want) {
		t.Errorf("schema differs from schema_0013.sql\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestOpenRefusesWhatIsNoSQLiteFile(t *testing.T) {
	for _, u := range []string{"", "postgresql://user:secret@host/db", "sqlite://", "sqlite:///"} {
		_, err := db.Open(u)
		if err == nil {
			t.Errorf("Open(%q) worked", u)
		} else if strings.Contains(err.Error(), "secret") {
			t.Errorf("Open(%q) says %q: it has the password", u, err)
		}
	}
}

func TestTimeFormat(t *testing.T) {
	conn := migrated(t)
	at := time.Date(2026, 12, 20, 7, 5, 3, 400_000, time.UTC)
	exec(t, conn, `INSERT INTO ai_calls (at, purpose) VALUES (?, 'x')`, db.Time{Time: at})
	// What Python reads
	var text string
	if err := conn.QueryRow("SELECT CAST(at AS TEXT) FROM ai_calls").Scan(&text); err != nil || text != "2026-12-20 07:05:03.000400" {
		t.Errorf("stored %q, %v; want 2026-12-20 07:05:03.000400", text, err)
	}
	// What Go reads back
	var back db.Time
	if err := conn.QueryRow("SELECT at FROM ai_calls").Scan(&back); err != nil || !back.Equal(at) {
		t.Errorf("read back %v, %v; want %v", back.Time, err, at)
	}
	// Python's text without the fraction reads too; a zone is written as UTC
	var plain db.Time
	if err := plain.Scan("2026-12-20 07:05:03"); err != nil || !plain.Equal(at.Add(-400*time.Microsecond)) {
		t.Errorf("read %v, %v", plain.Time, err)
	}
	zurich, err := time.LoadLocation("Europe/Zurich")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := (db.Time{Time: at.In(zurich)}).Value(); v != "2026-12-20 07:05:03.000400" {
		t.Errorf("Value in Zurich = %v, want UTC", v)
	}
	// NULL
	var null db.NullTime
	if err := conn.QueryRow("SELECT NULL").Scan(&null); err != nil || null.Valid {
		t.Errorf("NULL read as %v, %v", null, err)
	}
}

func TestJSONLikePython(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{[]any{"Ä", struct {
			A int `json:"a"`
		}{1}}, `["\u00c4", {"a": 1}]`},
		// Python's order is the order the code builds the dict in: the struct's fields
		{struct {
			B int `json:"b"`
			A int `json:"a"`
		}{1, 2}, `{"b": 1, "a": 2}`},
		{rawJSON(`{"z":1,"a":[1.0,{"y":"ä"}]}`), `{"z": 1, "a": [1.0, {"y": "\u00e4"}]}`},
		{[]string{}, `[]`},
		// A nil slice is Python's empty list, not null; a nil pointer is null
		{[]string(nil), `[]`},
		{struct {
			Steps []string `json:"steps"`
			Note  *string  `json:"note"`
		}{}, `{"steps": [], "note": null}`},
		{struct {
			Name  string  `json:"name"`
			Items []int   `json:"items"`
			Skip  string  `json:"-"`
			Qty   float64 `json:"qty"`
			Opt   *string `json:"opt,omitempty"`
		}{Name: `a"b\`, Items: []int{1, 2}, Qty: 2}, `{"name": "a\"b\\", "items": [1, 2], "qty": 2.0}`},
		{"😀\n\x7f", `"\ud83d\ude00\n\u007f"`},
		{[]float64{0.1, 1e-05, 1.5e16, 1e15, 123456789.125, -0.5, 100}, `[0.1, 1e-05, 1.5e+16, 1000000000000000.0, 123456789.125, -0.5, 100.0]`},
		{[]any{nil, true, false}, `[null, true, false]`},
	}
	for _, c := range cases {
		got, err := (db.JSON[any]{V: c.in}).Value()
		if err != nil || got != c.want {
			t.Errorf("%#v: %v, %v; want %s", c.in, got, err, c.want)
		}
	}
	// A map has no order: refused, also inside a value
	for _, m := range []any{map[string]int{"b": 2, "a": 1}, []any{map[string]any{"a": 1}}} {
		if _, err := (db.JSON[any]{V: m}).Value(); err == nil {
			t.Errorf("%#v was written", m)
		}
	}
	// ... and back
	var back db.JSON[[]any]
	if err := back.Scan(`["\u00c4", {"a": 1}]`); err != nil || back.V[0] != "Ä" {
		t.Errorf("read back %v, %v", back.V, err)
	}
	var null db.JSON[[]string]
	if err := null.Scan(nil); err != nil || null.V != nil {
		t.Errorf("NULL read as %v, %v", null.V, err)
	}
}

type rawJSON string

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

func TestDateFormat(t *testing.T) {
	conn := migrated(t)
	day := db.Date{Time: time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)}
	exec(t, conn, `INSERT INTO week_closures (start, "end", closed_at) VALUES (?, ?, ?)`, day,
		db.Date{Time: day.AddDate(0, 0, 6)}, db.Time{Time: day.Time})
	// What Python reads
	var start, end string
	if err := conn.QueryRow(`SELECT CAST(start AS TEXT), CAST("end" AS TEXT) FROM week_closures`).Scan(&start, &end); err != nil ||
		start != "2026-12-14" || end != "2026-12-20" {
		t.Errorf("stored %q, %q, %v; want 2026-12-14, 2026-12-20", start, end, err)
	}
	// A comparison on the text finds it
	var n int
	if err := conn.QueryRow(`SELECT count(*) FROM week_closures WHERE start <= '2026-12-14'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("WHERE start <= '2026-12-14' found %d, %v", n, err)
	}
	// What Go reads back, and a time of day or zone is dropped
	var back db.Date
	if err := conn.QueryRow("SELECT start FROM week_closures").Scan(&back); err != nil || !back.Equal(day.Time) {
		t.Errorf("read back %v, %v", back.Time, err)
	}
	zurich, _ := time.LoadLocation("Europe/Zurich")
	if v, _ := (db.Date{Time: time.Date(2026, 12, 14, 23, 30, 0, 0, zurich)}).Value(); v != "2026-12-14" {
		t.Errorf("Value = %v, want 2026-12-14", v)
	}
	var null db.NullDate
	if err := conn.QueryRow("SELECT NULL").Scan(&null); err != nil || null.Valid {
		t.Errorf("NULL read as %v, %v", null, err)
	}
}

// A database of before gets the added table at the start and keeps what it has; its version stays, so the backend of
// before still takes it after an undone update.
func TestSetupAddsTheAddedTable(t *testing.T) {
	conn := migrated(t)
	exec(t, conn, "DROP TABLE shopping_names")
	for range 2 {
		if err := db.Setup(conn); err != nil {
			t.Fatal(err)
		}
		exec(t, conn, "INSERT INTO shopping_names (\"key\", name) VALUES ('a' || (SELECT count(*) FROM shopping_names), 'B')")
	}
	if n := count(t, conn, "shopping_names"); n != 2 {
		t.Errorf("%d names, want the 2 that were stored", n)
	}
	if n := count(t, conn, "alembic_version WHERE version_num = '0013'"); n != 1 {
		t.Error("the version changed")
	}
}
