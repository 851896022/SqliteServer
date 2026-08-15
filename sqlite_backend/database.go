package sqlite_backend

import (
	sqldb "database/sql"

	"github.com/dolthub/go-mysql-server/sql"
)

// Database is a SQL database backed by a single SQLite file.
type Database struct {
	db       *sqldb.DB
	name     string
	writable bool
}

var _ sql.Database = (*Database)(nil)
var _ sql.ViewDatabase = (*Database)(nil)
var _ sql.TriggerDatabase = (*Database)(nil)

// NewDatabase returns a database backed by the given SQLite handle. When
// writable is false, its tables are exposed as read-only.
func NewDatabase(db *sqldb.DB, name string, writable bool) *Database {
	return &Database{db: db, name: name, writable: writable}
}

// Name implements sql.Nameable.
func (d *Database) Name() string {
	return d.name
}

// GetTableInsensitive implements sql.Database.
func (d *Database) GetTableInsensitive(ctx *sql.Context, tblName string) (sql.Table, bool, error) {
	names, err := d.GetTableNames(ctx)
	if err != nil {
		return nil, false, err
	}
	tables := make(map[string]sql.Table, len(names))
	for _, name := range names {
		var tbl sql.Table
		var err error
		if d.writable {
			tbl, err = NewWritableTable(d.db, name)
		} else {
			tbl, err = NewTable(d.db, name)
		}
		if err != nil {
			return nil, false, err
		}
		tables[name] = tbl
	}
	t, ok := sql.GetTableInsensitive(tblName, tables)
	return t, ok, nil
}

// GetTableNames implements sql.Database.
func (d *Database) GetTableNames(ctx *sql.Context) ([]string, error) {
	rows, err := d.db.QueryContext(ctx,
		"SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// CreateView implements sql.ViewDatabase. SQLite views are not supported, so
// view creation is rejected.
func (d *Database) CreateView(ctx *sql.Context, name string, selectStatement, createViewStmt string) error {
	return sql.ErrUnsupportedFeature.New("CREATE VIEW on SQLite tables")
}

// DropView implements sql.ViewDatabase.
func (d *Database) DropView(ctx *sql.Context, name string) error {
	return sql.ErrViewDoesNotExist.New(d.name, name)
}

// GetViewDefinition implements sql.ViewDatabase. No views exist in SQLite.
func (d *Database) GetViewDefinition(ctx *sql.Context, viewName string) (sql.ViewDefinition, bool, error) {
	return sql.ViewDefinition{}, false, nil
}

// AllViews implements sql.ViewDatabase.
func (d *Database) AllViews(ctx *sql.Context) ([]sql.ViewDefinition, error) {
	return nil, nil
}

// GetTriggers implements sql.TriggerDatabase. SQLite handles triggers natively
// on the underlying file; none are tracked by this layer.
func (d *Database) GetTriggers(ctx *sql.Context) ([]sql.TriggerDefinition, error) {
	return nil, nil
}

// CreateTrigger implements sql.TriggerDatabase.
func (d *Database) CreateTrigger(ctx *sql.Context, definition sql.TriggerDefinition) error {
	return sql.ErrUnsupportedFeature.New("CREATE TRIGGER on SQLite tables")
}

// DropTrigger implements sql.TriggerDatabase.
func (d *Database) DropTrigger(ctx *sql.Context, name string) error {
	return sql.ErrTriggerDoesNotExist.New(name)
}
