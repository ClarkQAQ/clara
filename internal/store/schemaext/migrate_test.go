package schemaext

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"clara/internal/testutil/postgresfixture"
	"entgo.io/ent"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/schema"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func TestDetachedUpgrade(t *testing.T) {
	for _, backend := range []string{dialect.SQLite, dialect.Postgres} {
		t.Run(backend, func(t *testing.T) {
			driver, url := "sqlite", ":memory:?_pragma=foreign_keys(1)"
			if backend == dialect.Postgres {
				driver, url = "pgx", postgresfixture.DSN(t)
			}
			db, err := sql.Open(driver, url)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			migrate := func(enabled, upgrade bool) {
				t.Helper()
				id := &schema.Column{Name: "id", Type: field.TypeInt64}
				table := schema.NewTable("records").AddPrimary(id)
				if enabled {
					table.AddColumn(&schema.Column{Name: "team", Type: field.TypeString, Nullable: true})
					table.AddIndex("records_team", false, []string{"team"})
					parent := &schema.Column{Name: "parent_id", Type: field.TypeInt64, Nullable: true}
					table.AddColumn(parent)
					table.AddColumn(&schema.Column{Name: "rank", Type: field.TypeInt64, Default: 7})
					table.AddForeignKey(&schema.ForeignKey{Symbol: "records_parent", Columns: []*schema.Column{parent}, RefTable: table, RefColumns: []*schema.Column{id}, OnDelete: schema.SetNull})
				}
				if upgrade {
					table.AddColumn(&schema.Column{Name: "category", Type: field.TypeString, Nullable: true})
					table.AddIndex("records_category", false, []string{"category"})
				}
				m, err := schema.NewMigrate(entsql.OpenDB(backend, db), schema.WithDiffHook(PreserveDetached))
				if err != nil {
					t.Fatal(err)
				}
				if err = m.Create(t.Context(), table); err != nil {
					t.Fatal(err)
				}
			}
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			migrate(false, false)
			exec("INSERT INTO records(id) VALUES(1)")
			migrate(true, false)
			exec("UPDATE records SET team='north',parent_id=1,rank=8 WHERE id=1")
			migrate(false, false)
			exec("INSERT INTO records(id) VALUES(2)")
			migrate(false, true)
			if _, err := db.Exec("INSERT INTO records(id,parent_id) VALUES(4,42)"); err == nil {
				t.Fatal("lost detached foreign key")
			}
			exec("INSERT INTO records(id,category) VALUES(3,'new')")
			migrate(true, true)
			migrate(true, true)
			var count int
			if err := db.QueryRow("SELECT count(*) FROM records WHERE (id=1 AND team='north' AND parent_id=1 AND rank=8) OR (id IN (2,3) AND team IS NULL AND rank=7)").Scan(&count); err != nil || count != 3 {
				t.Fatalf("got %d: %v", count, err)
			}
			if backend == dialect.SQLite {
				if err := db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE type='index' AND name IN ('records_team','records_category')").Scan(&count); err != nil || count != 2 {
					t.Fatalf("indexes %d: %v", count, err)
				}
			}
		})
	}
}

func TestSchemaContributions(t *testing.T) {
	base := []ent.Field{field.String("name").StorageKey("label")}
	ok := Part[ent.Field]{"custom/site", []ent.Field{field.String("extra").Optional(), field.Bool("active").Default(false)}}
	if got := Fields("cloud.Note", "modules/notes", base, ok); len(got) != 3 {
		t.Fatal(got)
	}
	if got := Indexes("cloud.Note", "modules/notes", nil, Part[ent.Index]{"custom/site", []ent.Index{index.Fields("extra")}}); len(got) != 1 {
		t.Fatal(got)
	}
	for _, bad := range []ent.Field{field.String("name").Optional(), field.String("label").Optional(), field.Int("required"), field.String("alias").Unique().Optional()} {
		func() {
			defer func() {
				if msg := fmt.Sprint(recover()); !strings.Contains(msg, "cloud.Note") || !strings.Contains(msg, "custom/site") {
					t.Errorf("bad conflict: %s", msg)
				}
			}()
			Fields("cloud.Note", "modules/notes", base, Part[ent.Field]{"custom/site", []ent.Field{bad}})
		}()
	}
}
