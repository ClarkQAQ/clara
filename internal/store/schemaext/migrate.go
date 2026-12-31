package schemaext

import (
	"ariga.io/atlas/sql/schema"
	entschema "entgo.io/ent/dialect/sql/schema"
)

// PreserveDetached is used with additive migrations. Suppressing DROP COLUMN
// alone cannot preserve unselected columns when SQLite rebuilds a table from
// its desired definition. Carry those columns and their indexes into that
// definition as well. PostgreSQL can also drop foreign keys on retained
// columns. A table missing entirely is already ignored by Ent.
func PreserveDetached(next entschema.Differ) entschema.Differ {
	return entschema.DiffFunc(func(current, desired *schema.Schema) ([]schema.Change, error) {
		for _, table := range desired.Tables {
			old, ok := current.Table(table.Name)
			if !ok {
				continue
			}
			for _, fk := range old.ForeignKeys {
				if _, ok := table.ForeignKey(fk.Symbol); ok {
					continue
				}
				for _, col := range fk.Columns {
					if _, ok := table.Column(col.Name); !ok {
						link := *fk
						link.Table = table
						table.AddForeignKeys(&link)
						break
					}
				}
			}
			for _, c := range old.Columns {
				if _, ok := table.Column(c.Name); !ok {
					table.AddColumns(c)
				}
			}
			for _, idx := range old.Indexes {
				if _, ok := table.Index(idx.Name); ok {
					continue
				}
				copy := *idx
				copy.Table = table
				copy.Parts = nil
				for _, part := range idx.Parts {
					p := *part
					if p.C != nil {
						p.C, _ = table.Column(p.C.Name)
					}
					copy.Parts = append(copy.Parts, &p)
				}
				table.AddIndexes(&copy)
			}
		}
		return next.Diff(current, desired)
	})
}
