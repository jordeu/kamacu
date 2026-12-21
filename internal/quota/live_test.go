package quota

import (
	"os"
	"testing"
	"time"
)

// Opt in to a single read-only quota check on the server host. Never log the
// account, credential, balance, model IDs or response body, even on failure.
func TestLiveUsage(t *testing.T) {
	id := os.Getenv("KAMACU_QUOTA_LIVE")
	if id == "" {
		t.Skip("set KAMACU_QUOTA_LIVE to a provider ID to exercise a local CLI login")
	}
	build := providers[id]
	if build == nil {
		t.Fatal("unknown provider")
	}
	res := build(Config{}).Get(t.Context(), false)
	if res.State != "ok" || res.FetchedAt == nil || len(res.Windows) == 0 {
		t.Fatalf("no live %s quota windows (state %q)", id, res.State)
	}
	for _, w := range res.Windows {
		if w.Label == "" || w.Utilization < 0 {
			t.Fatal("invalid window")
		}
		if w.ResetsAt != nil {
			if _, err := time.Parse(time.RFC3339, *w.ResetsAt); err != nil {
				t.Fatal("invalid reset timestamp")
			}
		}
	}
	t.Logf("%s returned %d windows (plan reported: %t, credits reported: %t)", id, len(res.Windows), res.Plan != "", res.Credits != nil)
}
