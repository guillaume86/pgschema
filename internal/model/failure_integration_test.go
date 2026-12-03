package model_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	planCmd "github.com/pgplex/pgschema/cmd/plan"
	"github.com/pgplex/pgschema/internal/model"
	"github.com/pgplex/pgschema/ir"
	"github.com/pgplex/pgschema/testutil"
)

// merp fork, patch 9 (failure.go, merp#2374): a plan whose desired state
// cannot be materialized names the object that failed as fields, on the
// --output-json path, so its caller never reads the sentence. The human line
// on stderr and the exit code stay as they were.
func TestMaterializeFailureNamesTheObject(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	pg := testutil.SetupPostgres(t)
	defer pg.Stop()
	conn, host, port, db, user, password := testutil.ConnectToPostgres(t, pg)
	defer conn.Close()

	dir := t.TempDir()
	connArgs := []string{"--host", host, "--port", fmt.Sprint(port), "--db", db, "--user", user, "--password", password, "--sslmode", "disable", "--schema", "merp"}

	// The target holds the view, so the plan materializes the desired state;
	// the document renames the column the view's SELECT still reads.
	materialize(t, conn, "merp", saleTable+"\nCREATE VIEW sale_total AS "+saleTotal+";")
	inspected, err := ir.NewInspector(conn, nil).BuildIR(context.Background(), "merp")
	if err != nil {
		t.Fatal(err)
	}
	for _, column := range inspected.Schemas["merp"].Tables["tests_reporting_sale"].Columns {
		if column.Name == "amount" {
			column.Name = "net"
		}
	}
	inspected.Schemas["merp"].Views = map[string]*ir.View{"sale_total": {Schema: "merp", Name: "sale_total", Definition: saleTotal}}
	stale := filepath.Join(dir, "stale.pgmodel")
	writeDocument(t, stale, inspected, nil)
	// The consumer's case: the column renamed by the refactor block, which
	// runs in the plan's session before the materialization.
	renamed := filepath.Join(dir, "renamed.pgmodel")
	writeDocument(t, renamed, inspected, []map[string]string{{"op": "rename", "kind": "column", "from": "merp.tests_reporting_sale.amount", "to": "merp.tests_reporting_sale.net"}})

	failsNamingTheView := func(t *testing.T, document, out string) {
		t.Helper()
		err := execute(planCmd.PlanCmd, append(connArgs, "--file", document, "--in-transaction", "--output-json", out)...)
		if err == nil {
			t.Fatal("the plan fails")
		}
		if want := "materialize the desired state in pg_temp: CREATE OR REPLACE VIEW sale_total AS"; !strings.HasPrefix(err.Error(), want) ||
			!strings.HasSuffix(err.Error(), ": ERROR: column s.amount does not exist (SQLSTATE 42703)") {
			t.Errorf("the human line is unchanged, got %q", err.Error())
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(readFile(t, out)), &got); err != nil {
			t.Fatalf("the failure is one JSON document: %v", err)
		}
		want := map[string]any{"failure": map[string]any{
			"stage":    "materialize",
			"kind":     "view",
			"name":     "sale_total",
			"sqlstate": "42703",
			"message":  "column s.amount does not exist",
		}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the failure's fields:\n got %v\nwant %v", got, want)
		}
	}

	t.Run("a view reading a column its table does not hold is named in the JSON output", func(t *testing.T) {
		failsNamingTheView(t, stale, filepath.Join(dir, "stale.json"))
	})

	t.Run("a rename under the view's stale SELECT is named in the JSON output", func(t *testing.T) {
		failsNamingTheView(t, renamed, filepath.Join(dir, "renamed.json"))
		var amount bool
		if err := conn.QueryRow(`SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'merp' AND table_name = 'tests_reporting_sale' AND column_name = 'amount')`).Scan(&amount); err != nil || !amount {
			t.Errorf("the rename is rolled back, the target as committed: amount present %v, %v", amount, err)
		}
	})

	t.Run("a failure other than materializing an object writes no JSON", func(t *testing.T) {
		out := filepath.Join(dir, "other.json")
		args := append(connArgs[:len(connArgs)-1:len(connArgs)-1], "other", "--file", stale, "--in-transaction", "--output-json", out)
		if err := execute(planCmd.PlanCmd, args...); err == nil {
			t.Fatal("a plan for a schema the document does not declare fails")
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("no JSON output, got %v", err)
		}
	})
}

func writeDocument(t *testing.T, path string, state *ir.IR, refactor []map[string]string) {
	t.Helper()
	document := map[string]any{"specVersion": model.SpecVersion, "model": state}
	if refactor != nil {
		document["refactor"] = refactor
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
