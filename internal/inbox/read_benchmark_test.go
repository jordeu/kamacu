package inbox

import "testing"

// Keep a large archive behind a small active queue. Each notification shares
// two task links so the benchmark includes board resolution and JSON decoding.
func BenchmarkInboxReads(b *testing.B) {
	s, _ := fixture(b)
	if _, err := s.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<5100)
		INSERT INTO inbox_questions(id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at,origin)
		SELECT printf('q%04d',n),'','source',n,'Summary','Context','Question','[]',
			CASE WHEN n<=5000 THEN 'answered' ELSE 'pending' END,n,n,n,'notification' FROM seq;
		INSERT INTO notification_task_links(question_id,task_id,role,source)
		SELECT q.id,t.id,'review','test' FROM inbox_questions q CROSS JOIN tasks t`); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name             string
		archived, oldest bool
	}{
		{"ArchivedNewest", true, false},
		{"ArchivedOldest", true, true},
		{"PendingOldest", false, true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			for b.Loop() {
				page, err := s.ListWithOrder(b.Context(), nil, tc.archived, 0, tc.oldest)
				if err != nil || len(page.Items) != 50 || !page.HasMore {
					b.Fatalf("got %d items, more=%t: %v", len(page.Items), page.HasMore, err)
				}
			}
		})
	}
	b.Run("CatchUp100", func(b *testing.B) {
		for b.Loop() {
			items, err := s.CatchUp(b.Context())
			if err != nil || len(items) != 100 {
				b.Fatalf("got %d items: %v", len(items), err)
			}
		}
	})
}
