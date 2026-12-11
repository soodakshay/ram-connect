package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// sealedColumn is a column of sealed values and the purpose they're sealed
// under, now and before the rename to ram-connect (Dec 11).
type sealedColumn struct {
	table, column       string
	purpose, oldPurpose []byte
}

// Until Dec 11 every purpose said ram-remote. Opening the database reseals
// any value still under its old purpose, so nothing saved before the
// rename is lost.
var renamedPurposes = []sealedColumn{
	{"ram_session", "sealed", sessionPurpose, []byte("ram-remote session v1")},
	{"trips", "sealed", tripPurpose, []byte("ram-remote trip v1")},
	{"trip_tags", "sealed_note", tripTagPurpose, []byte("ram-remote trip tag v1")},
	{"service_records", "sealed_note", serviceNotePurpose, []byte("ram-remote service note v1")},
}

// sealedRow is one sealed value and the row it's in.
type sealedRow struct {
	RowID  string
	Sealed []byte
}

// resealRenamedPurposes reseals the values sealed under an old purpose.
// Values that don't open that way (already resealed, or sealed with another
// key) are left as they are.
func (p *Postgres) resealRenamedPurposes(ctx context.Context) error {
	for _, column := range renamedPurposes {
		if err := p.resealColumn(ctx, column); err != nil {
			return err
		}
	}
	return nil
}

func (p *Postgres) resealColumn(ctx context.Context, column sealedColumn) error {
	// The table and column names are this file's own, never from outside.
	rows, _ := p.pool.Query(ctx, fmt.Sprintf(`SELECT ctid::text, %s FROM %s WHERE %s IS NOT NULL`,
		column.column, column.table, column.column))
	found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[sealedRow])
	if err != nil {
		return databaseTrouble("reading values sealed before the rename", err)
	}
	for _, row := range found {
		plain, err := p.sealer.open(column.oldPurpose, row.Sealed)
		if err != nil {
			continue
		}
		_, err = p.pool.Exec(ctx, fmt.Sprintf(`UPDATE %s SET %s = $1 WHERE ctid = $2::tid`, column.table, column.column),
			p.sealer.seal(column.purpose, plain), row.RowID)
		if err != nil {
			return databaseTrouble("resealing a value from before the rename", err)
		}
	}
	return nil
}
