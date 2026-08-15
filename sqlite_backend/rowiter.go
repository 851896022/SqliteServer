package sqlite_backend

import (
	sqldb "database/sql"
	"io"

	"github.com/dolthub/go-mysql-server/sql"
)

// rowIter streams rows from a SQLite query result and converts each value to
// the declared schema type.
type rowIter struct {
	rows   *sqldb.Rows
	schema sql.Schema
}

// Next implements sql.RowIter.
func (i *rowIter) Next(ctx *sql.Context) (sql.Row, error) {
	if i.rows == nil {
		return nil, io.EOF
	}
	if !i.rows.Next() {
		err := i.rows.Err()
		if err != nil {
			return nil, err
		}
		return nil, io.EOF
	}

	vals := make([]interface{}, len(i.schema))
	ptrs := make([]interface{}, len(i.schema))
	for n := range vals {
		ptrs[n] = &vals[n]
	}
	if err := i.rows.Scan(ptrs...); err != nil {
		return nil, err
	}

	row := make(sql.Row, len(i.schema))
	for n, col := range i.schema {
		if vals[n] == nil {
			row[n] = nil
			continue
		}
		converted, _, err := col.Type.Convert(ctx, vals[n])
		if err != nil {
			row[n] = vals[n]
			continue
		}
		row[n] = converted
	}
	return row, nil
}

// Close implements sql.RowIter.
func (i *rowIter) Close(ctx *sql.Context) error {
	if i.rows != nil {
		err := i.rows.Close()
		i.rows = nil
		return err
	}
	return nil
}
