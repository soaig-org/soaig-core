package store_test

import (
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestForgetAudit(t *testing.T) {
	const day = 24 * time.Hour
	url := testdb.New(t)
	s := open(t, url)
	execute(t, url, `DELETE FROM audit_log; INSERT INTO audit_log (at, author, action, kind, name)
		SELECT now() - interval '1 day' * age, 'ada', 'create', 'user', age::text FROM unnest(ARRAY[400, 40, 8, 1]) age`)
	for _, step := range []struct {
		age           time.Duration
		deleted, left int
	}{{365 * day, 1, 3}, {365 * day, 0, 3}, {30 * day, 1, 2}, {time.Second, 1, 1}} {
		deleted, err := s.ForgetAudit(t.Context(), step.age)
		if err != nil || int(deleted) != step.deleted {
			t.Errorf("%v: %d entries deleted, %v", step.age, deleted, err)
		}
		if left, err := s.Audit(t.Context(), store.AuditFilter{Limit: 10}); err != nil || len(left) != step.left {
			t.Errorf("%v: %d entries left, %v", step.age, len(left), err)
		}
	}
}
