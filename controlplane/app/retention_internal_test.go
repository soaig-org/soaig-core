package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// oldEntries has three entries to delete, then fails.
type oldEntries struct{ asked []time.Duration }

func (o *oldEntries) ForgetAudit(_ context.Context, age time.Duration) (int64, error) {
	o.asked = append(o.asked, age)
	if len(o.asked) > 1 {
		return 0, errors.New("broken")
	}
	return 3, nil
}

func TestRetention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs strings.Builder
		entries := &oldEntries{}
		ctx, cancel := context.WithTimeout(t.Context(), 36*time.Hour)
		defer cancel()
		retention{store: entries, age: time.Hour, logger: slog.New(slog.NewTextHandler(&logs, nil))}.run(ctx)
		if len(entries.asked) != 2 || entries.asked[0] != time.Hour {
			t.Errorf("asked %v", entries.asked)
		}
		if !strings.Contains(logs.String(), "count=3") || !strings.Contains(logs.String(), "error=broken") {
			t.Error(&logs)
		}
	})
}
