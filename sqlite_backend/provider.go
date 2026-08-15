package sqlite_backend

import (
	sqldb "database/sql"
	"strings"

	"github.com/dolthub/go-mysql-server/sql"
)

// DatabaseProvider exposes a single SQLite database to the engine.
type DatabaseProvider struct {
	db       *sqldb.DB
	dbName   string
	writable bool
}

var _ sql.DatabaseProvider = (*DatabaseProvider)(nil)

// NewDatabaseProvider returns a provider serving the given SQLite handle under
// the name dbName. When writable is false, tables are exposed as read-only.
func NewDatabaseProvider(db *sqldb.DB, dbName string, writable bool) *DatabaseProvider {
	return &DatabaseProvider{db: db, dbName: dbName, writable: writable}
}

// Database implements sql.DatabaseProvider.
func (p *DatabaseProvider) Database(ctx *sql.Context, name string) (sql.Database, error) {
	if !p.HasDatabase(ctx, name) {
		return nil, sql.ErrDatabaseNotFound.New(name)
	}
	return NewDatabase(p.db, p.dbName, p.writable), nil
}

// HasDatabase implements sql.DatabaseProvider.
func (p *DatabaseProvider) HasDatabase(ctx *sql.Context, name string) bool {
	return strings.EqualFold(name, p.dbName)
}

// AllDatabases implements sql.DatabaseProvider.
func (p *DatabaseProvider) AllDatabases(ctx *sql.Context) []sql.Database {
	return []sql.Database{NewDatabase(p.db, p.dbName, p.writable)}
}
