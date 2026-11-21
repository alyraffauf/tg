package app

import (
	"context"
	"testing"
)

func TestCompleteIssue(t *testing.T) {
	for _, expectedCID := range []string{"", testCID, "stale"} {
		t.Run("expectedCID="+expectedCID, func(t *testing.T) {
			service, _, origin := migrationService(t)
			result, err := service.SetIssueState(context.Background(), migrationTarget(), "ticket", "completed", expectedCID)
			if expectedCID == "stale" {
				if err == nil || len(origin.procedureMethods) != 0 {
					t.Fatalf("stale completion must fail without writing: result=%+v err=%v", result, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result.State != "completed" || result.URI == "" || result.CID == "" {
				t.Fatalf("invalid completion receipt: %+v", result)
			}
			saved := origin.procedureInputs[0]["record"].(map[string]any)
			if saved["state"] != "completed" {
				t.Fatalf("saved state=%v", saved["state"])
			}
		})
	}
}
