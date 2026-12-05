package browser

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPackageInspectionWorkerBlocksUnrelatedRepositoryWithoutBrowser(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("optional Node runtime unavailable")
	}
	program, err := filepath.Abs("../../../browser/observe-package-access.mjs")
	if err != nil {
		t.Fatal(err)
	}
	r := requestFixture(t)
	// Even on macOS the executable must stop before launching UI for o/r.
	r.CreatedAt = time.Now().UTC()
	r.ExpiresAt = r.CreatedAt.Add(5 * time.Minute)
	executor, err := NewExecutor(Options{Program: program, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	reply, err := executor.Run(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	if reply.State != "unavailable" || reply.Reason != "capability-unavailable" ||
		reply.Complete || reply.Observation != nil || reply.Submitted || reply.Actor.ID != 0 {
		t.Fatalf("unexpected read-only browser worker reply: %+v", reply)
	}
}
