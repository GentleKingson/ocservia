package migrations

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestEmbeddedGooseMigrationsParseCleanly(t *testing.T) {
	fsys, err := migrationFS()
	if err != nil {
		t.Fatalf("load embedded migrations: %v", err)
	}
	cfg, err := pgx.ParseConfig("postgres://127.0.0.1:5432/ocservia")
	if err != nil {
		t.Fatalf("parse dummy pgx config: %v", err)
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, db, fsys, goose.WithAllowOutofOrder(false))
	if err != nil {
		t.Fatalf("parse embedded goose migrations: %v", err)
	}
	sources := provider.ListSources()
	if len(sources) == 0 || sources[0].Version <= 0 || !strings.HasSuffix(sources[0].Path, "_baseline.sql") {
		t.Fatalf("first embedded migration must be a positive numbered baseline: %v", sources)
	}
}

func TestAppliedSchemaVersion(t *testing.T) {
	// A rolled baseline followed by nonconsecutive forward migration numbers.
	sources := []*goose.Source{{Version: 12}, {Version: 15}, {Version: 19}}
	for _, tt := range []struct {
		name     string
		versions map[int64]bool
		want     int64
		wantErr  string
	}{
		{"initial", map[int64]bool{0: true}, 0, ""},
		{"incremental", map[int64]bool{0: true, 9: true, 12: true, 15: true}, 15, ""},
		{"at head", map[int64]bool{0: true, 2: false, 12: true, 15: true, 19: true}, 19, ""},
		{"missing initial", map[int64]bool{12: true}, 0, "initial version 0"},
		{"invalid initial", map[int64]bool{0: false}, 0, "initial version 0"},
		{"below baseline", map[int64]bool{0: true, 11: true}, 0, "below baseline 12"},
		{"above head", map[int64]bool{0: true, 12: true, 15: true, 19: true, 20: true}, 0, "newer than embedded head 19"},
		{"hole at head", map[int64]bool{0: true, 12: true, 19: true}, 0, "missing applied migration 15"},
		{"rolled back migration", map[int64]bool{0: true, 12: true, 15: false}, 0, "invalid Goose migration state for version 15"},
		{"foreign branch", map[int64]bool{0: true, 12: true, 14: true, 15: true}, 0, "outside the supported branch"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := appliedSchemaVersion(sources, tt.versions)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got error %v, want %q", err, tt.wantErr)
				}
			} else if err != nil || got != tt.want {
				t.Fatalf("got version %d, err %v; want version %d", got, err, tt.want)
			}
		})
	}
}
