package app

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrintDoctorReport(t *testing.T) {
	var buf bytes.Buffer
	code := printDoctorReport(&buf, []doctorCheck{
		{Name: "config", Status: statusPass, Detail: "env=development"},
		{Name: "redis", Status: statusWarn, Detail: "unreachable"},
	}, false)
	if code != 0 {
		t.Fatalf("expected exit 0 when no failures, got %d", code)
	}
	if !strings.Contains(buf.String(), "[PASS] config") || !strings.Contains(buf.String(), "[WARN] redis") {
		t.Fatalf("unexpected report text:\n%s", buf.String())
	}

	buf.Reset()
	code2 := printDoctorReport(&buf, []doctorCheck{
		{Name: "database", Status: statusFail, Detail: "connection refused"},
	}, true)
	if code2 != 1 {
		t.Fatalf("expected exit 1 on failure, got %d", code2)
	}
	var payload map[string]any
	if err := json.Unmarshal(buf.Bytes(), &payload); err != nil {
		t.Fatalf("expected valid json output, got %v", err)
	}
	if payload["healthy"] != false {
		t.Fatalf("expected healthy=false, got %+v", payload)
	}
}

// TestRunDoctor_UnreachableDBExitsNonZero makes sure a broken database wiring is
// reported as an unhealthy stack. The check points at a closed port on purpose:
// clearing the env vars is not enough, because config then falls back to the
// localhost development DSN, which resolves to a live Postgres whenever the
// compose stack is up (exactly what happens in the E2E workflow, where this test
// used to see `database PASS -> healthy=true -> exit 0`).
func TestRunDoctor_UnreachableDBExitsNonZero(t *testing.T) {
	const unreachable = "postgres://cobweb:cobweb@127.0.0.1:1/cobweb?sslmode=disable&connect_timeout=1"
	for _, name := range []string{"COBWEB_DATABASE_URL", "BG_DATABASE_URL", "BETTAGATE_DB_URL", "DATABASE_URL"} {
		t.Setenv(name, unreachable)
	}
	var buf bytes.Buffer
	code := RunDoctor(context.Background(), []string{"--json"}, &buf)
	if code != 1 {
		t.Fatalf("expected exit 1 when database is unreachable, got %d (%s)", code, buf.String())
	}
	if !strings.Contains(buf.String(), `"database"`) || !strings.Contains(buf.String(), `"status":"FAIL"`) {
		t.Fatalf("expected a FAIL database check in the report, got %s", buf.String())
	}
}
