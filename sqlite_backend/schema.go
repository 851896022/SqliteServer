package sqlite_backend

import (
	"strings"

	"github.com/dolthub/go-mysql-server/sql"
	"github.com/dolthub/go-mysql-server/sql/types"
)

// sqliteTypeToSQLType maps a SQLite declared column type to a go-mysql-server type.
// SQLite type affinity rules are approximated with a conservative mapping so that
// values pass through the engine unchanged.
func sqliteTypeToSQLType(declType string) sql.Type {
	up := strings.ToUpper(strings.TrimSpace(declType))

	switch {
	case strings.Contains(up, "BOOL"):
		return types.Boolean
	case strings.Contains(up, "INT"):
		return types.Int64
	case strings.Contains(up, "REAL"),
		strings.Contains(up, "FLOA"),
		strings.Contains(up, "DOUB"),
		strings.Contains(up, "NUMERIC"),
		strings.Contains(up, "DECIMAL"),
		strings.Contains(up, "MONEY"):
		return types.Float64
	case up == "" || strings.Contains(up, "BLOB"):
		return types.LongBlob
	default:
		return types.LongText
	}
}

// quoteIdent wraps an identifier in double quotes for safe use in SQL statements,
// escaping any embedded double quotes.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
