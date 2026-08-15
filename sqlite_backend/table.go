package sqlite_backend

import (
	sqldb "database/sql"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/dolthub/go-mysql-server/sql"
)

// Table is a SQLite-backed table.
type Table struct {
	db     *sqldb.DB
	name   string
	schema sql.Schema
	// pkOrds are the schema ordinals of the primary key columns, in key order.
	pkOrds []int
}

var _ sql.Table = (*Table)(nil)

// NewTable builds a read-only table by reading the schema from SQLite's PRAGMA
// table_info. Tables are read-only unless wrapped by NewWritableTable.
func NewTable(db *sqldb.DB, name string) (*Table, error) {
	t := &Table{db: db, name: name}
	if err := t.loadSchema(); err != nil {
		return nil, err
	}
	return t, nil
}

func (t *Table) loadSchema() error {
	rows, err := t.db.Query("PRAGMA table_info(" + quoteIdent(t.name) + ")")
	if err != nil {
		return err
	}
	defer rows.Close()

	type pkCol struct {
		order   int
		ordinal int
	}
	var pks []pkCol

	for rows.Next() {
		var cid, notnull, pk int
		var name, declType string
		var dflt sqldb.NullString
		if err := rows.Scan(&cid, &name, &declType, &notnull, &dflt, &pk); err != nil {
			return err
		}
		ordinal := len(t.schema)
		t.schema = append(t.schema, &sql.Column{
			Name:       name,
			Type:       sqliteTypeToSQLType(declType),
			Nullable:   notnull == 0,
			Source:     t.name,
			PrimaryKey: pk > 0,
		})
		if pk > 0 {
			pks = append(pks, pkCol{order: pk, ordinal: ordinal})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	sort.Slice(pks, func(i, j int) bool { return pks[i].order < pks[j].order })
	t.pkOrds = make([]int, len(pks))
	for i, p := range pks {
		t.pkOrds[i] = p.ordinal
	}
	return nil
}

// Name implements sql.Table.
func (t *Table) Name() string {
	return t.name
}

// String implements sql.Table.
func (t *Table) String() string {
	return t.name
}

// Schema implements sql.Table.
func (t *Table) Schema() sql.Schema {
	return t.schema
}

// Collation implements sql.Table.
func (t *Table) Collation() sql.CollationID {
	return sql.Collation_Default
}

type singlePartition struct{}

func (singlePartition) Key() []byte { return nil }

type singlePartitionIter struct {
	done bool
}

func (i *singlePartitionIter) Next(ctx *sql.Context) (sql.Partition, error) {
	if i.done {
		return nil, io.EOF
	}
	i.done = true
	return singlePartition{}, nil
}

func (i *singlePartitionIter) Close(ctx *sql.Context) error { return nil }

// Partitions implements sql.Table.
func (t *Table) Partitions(ctx *sql.Context) (sql.PartitionIter, error) {
	return &singlePartitionIter{}, nil
}

// PartitionRows implements sql.Table.
func (t *Table) PartitionRows(ctx *sql.Context, partition sql.Partition) (sql.RowIter, error) {
	query := "SELECT * FROM " + quoteIdent(t.name)
	rows, err := t.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &rowIter{rows: rows, schema: t.schema}, nil
}

// Inserter implements sql.InsertableTable.
func (t *writableTable) Inserter(ctx *sql.Context) sql.RowInserter {
	return newEditor(t.Table)
}

// Updater implements sql.UpdatableTable.
func (t *writableTable) Updater(ctx *sql.Context) sql.RowUpdater {
	return newEditor(t.Table)
}

// Deleter implements sql.DeletableTable.
func (t *writableTable) Deleter(ctx *sql.Context) sql.RowDeleter {
	return newEditor(t.Table)
}

// Truncate implements sql.TruncateableTable.
func (t *writableTable) Truncate(ctx *sql.Context) (int, error) {
	res, err := t.db.ExecContext(ctx, "DELETE FROM "+quoteIdent(t.name))
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// writableTable is a SQLite-backed table that also supports data modification.
type writableTable struct {
	*Table
}

var (
	_ sql.Table             = (*writableTable)(nil)
	_ sql.InsertableTable   = (*writableTable)(nil)
	_ sql.UpdatableTable    = (*writableTable)(nil)
	_ sql.DeletableTable    = (*writableTable)(nil)
	_ sql.TruncateableTable = (*writableTable)(nil)
)

// NewWritableTable builds a table that supports INSERT/UPDATE/DELETE/TRUNCATE.
func NewWritableTable(db *sqldb.DB, name string) (*writableTable, error) {
	t, err := NewTable(db, name)
	if err != nil {
		return nil, err
	}
	return &writableTable{Table: t}, nil
}

// keyOrds returns the ordinals used to match rows for UPDATE/DELETE. The primary
// key is preferred; keyless tables fall back to matching on all columns.
func (t *Table) keyOrds() []int {
	if len(t.pkOrds) > 0 {
		return t.pkOrds
	}
	ords := make([]int, len(t.schema))
	for i := range ords {
		ords[i] = i
	}
	return ords
}

// bindValue converts a go-mysql-server value into a value suitable for binding
// to a SQLite parameter.
func bindValue(v interface{}) interface{} {
	switch val := v.(type) {
	case bool:
		if val {
			return int64(1)
		}
		return int64(0)
	default:
		return v
	}
}

// editor applies row edits to SQLite. Each statement is wrapped in a
// transaction to keep multi-row operations atomic.
type editor struct {
	table *Table
	tx    *sqldb.Tx
	err   error
}

func newEditor(t *Table) *editor {
	return &editor{table: t}
}

var (
	_ sql.RowInserter = (*editor)(nil)
	_ sql.RowUpdater  = (*editor)(nil)
	_ sql.RowDeleter  = (*editor)(nil)
)

func (e *editor) StatementBegin(ctx *sql.Context) {
	if e.tx != nil {
		return
	}
	tx, err := e.table.db.BeginTx(ctx, nil)
	if err != nil {
		e.err = err
		return
	}
	e.tx = tx
}

func (e *editor) exec(ctx *sql.Context, query string, args ...interface{}) error {
	if e.err != nil {
		return e.err
	}
	if e.tx != nil {
		_, e.err = e.tx.ExecContext(ctx, query, args...)
	} else {
		_, e.err = e.table.db.ExecContext(ctx, query, args...)
	}
	return e.err
}

// Insert implements sql.RowInserter.
func (e *editor) Insert(ctx *sql.Context, row sql.Row) error {
	if len(row) != len(e.table.schema) {
		return fmt.Errorf("insert row has %d columns, expected %d", len(row), len(e.table.schema))
	}
	cols := make([]string, len(e.table.schema))
	placeholders := make([]string, len(e.table.schema))
	args := make([]interface{}, len(e.table.schema))
	for i, col := range e.table.schema {
		cols[i] = quoteIdent(col.Name)
		placeholders[i] = "?"
		args[i] = bindValue(row[i])
	}
	query := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)",
		quoteIdent(e.table.name), strings.Join(cols, ","), strings.Join(placeholders, ","))
	return e.exec(ctx, query, args...)
}

// Update implements sql.RowUpdater.
func (e *editor) Update(ctx *sql.Context, oldRow, newRow sql.Row) error {
	if len(oldRow) != len(e.table.schema) || len(newRow) != len(e.table.schema) {
		return fmt.Errorf("update row length mismatch")
	}
	setClauses := make([]string, 0, len(e.table.schema))
	args := make([]interface{}, 0, len(e.table.schema)+len(e.table.pkOrds))
	for i, col := range e.table.schema {
		setClauses = append(setClauses, quoteIdent(col.Name)+" = ?")
		args = append(args, bindValue(newRow[i]))
	}
	whereClause, whereArgs, err := e.whereClause(oldRow)
	if err != nil {
		return err
	}
	args = append(args, whereArgs...)
	query := fmt.Sprintf("UPDATE %s SET %s WHERE %s",
		quoteIdent(e.table.name), strings.Join(setClauses, ","), whereClause)
	return e.exec(ctx, query, args...)
}

// Delete implements sql.RowDeleter.
func (e *editor) Delete(ctx *sql.Context, row sql.Row) error {
	if len(row) != len(e.table.schema) {
		return fmt.Errorf("delete row length mismatch")
	}
	whereClause, args, err := e.whereClause(row)
	if err != nil {
		return err
	}
	query := fmt.Sprintf("DELETE FROM %s WHERE %s", quoteIdent(e.table.name), whereClause)
	return e.exec(ctx, query, args...)
}

// whereClause builds a matching predicate for a row using the key columns.
func (e *editor) whereClause(row sql.Row) (string, []interface{}, error) {
	conds := make([]string, 0, len(e.table.schema))
	args := make([]interface{}, 0, len(e.table.schema))
	for _, ord := range e.table.keyOrds() {
		col := e.table.schema[ord]
		v := row[ord]
		if v == nil {
			conds = append(conds, quoteIdent(col.Name)+" IS NULL")
		} else {
			conds = append(conds, quoteIdent(col.Name)+" = ?")
			args = append(args, bindValue(v))
		}
	}
	return strings.Join(conds, " AND "), args, nil
}

// StatementComplete implements sql.EditOpenerCloser.
func (e *editor) StatementComplete(ctx *sql.Context) error {
	if e.tx == nil {
		return e.err
	}
	if e.err != nil {
		rbErr := e.tx.Rollback()
		e.tx = nil
		if rbErr != nil {
			return rbErr
		}
		return e.err
	}
	err := e.tx.Commit()
	e.tx = nil
	return err
}

// DiscardChanges implements sql.EditOpenerCloser.
func (e *editor) DiscardChanges(ctx *sql.Context, errorEncountered error) error {
	if e.tx != nil {
		_ = e.tx.Rollback()
		e.tx = nil
	}
	e.err = errorEncountered
	return nil
}

// Close implements sql.RowInserter/RowUpdater/RowDeleter.
func (e *editor) Close(ctx *sql.Context) error {
	return e.StatementComplete(ctx)
}
