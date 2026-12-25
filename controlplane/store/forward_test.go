package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// forwarder collects what a store gives to send.
type forwarder struct {
	t     *testing.T
	store *store.Store
	err   error
}

func (f forwarder) next() (got store.Forwarded, more bool) {
	f.t.Helper()
	more, err := f.store.Forward(f.t.Context(), func(_ context.Context, waiting store.Forwarded) error {
		got = waiting
		return f.err
	})
	if !errors.Is(err, f.err) {
		f.t.Fatal(err)
	}
	return got, more
}

func (f forwarder) find(object string) {
	f.t.Helper()
	found := []store.FoundProblem{{ProblemKey: store.ProblemKey{Kind: "k", Object: object}, Severity: "info", Message: "m"}}
	if err := f.store.SaveProblems(f.t.Context(), found); err != nil {
		f.t.Fatal(err)
	}
}

func TestForward(t *testing.T) {
	url := testdb.New(t)
	f := forwarder{t: t, store: open(t, url)}
	ctx := store.WithAuthor(t.Context(), "ada")
	workspace := func(name string) {
		t.Helper()
		if _, err := f.store.CreateWorkspace(ctx, name, store.Settings{}); err != nil {
			t.Fatal(err)
		}
	}
	workspace("before")
	f.find("before")
	if got, more := f.next(); len(got.Audit)+len(got.Problems) != 0 || more {
		t.Errorf("what is before the SIEM is no news: %+v", got)
	}

	workspace("shop")
	f.find("after")
	execute(t, url, "UPDATE problems SET last_seen_at = now() - interval '1 hour' WHERE object = 'after'")
	f.find("before")
	in := store.SignIn{At: time.Now().UTC().Truncate(time.Microsecond), User: "ada", Method: "password", Client: "192.0.2.1"}
	if err := f.store.AddSignIn(ctx, in); err != nil {
		t.Fatal(err)
	}
	f.err = errors.New("the SIEM is down")
	f.next()
	f.err = nil
	got, more := f.next()
	if len(got.Audit) != 1 || got.Audit[0].Name != "shop" || got.Audit[0].Author != "ada" || got.Audit[0].After != nil || more {
		t.Errorf("%+v", got.Audit)
	}
	if p := got.Problems; len(p) != 2 || p[0].Object != "after" || p[0].Closed || p[1].Object != "after" || !p[1].Closed {
		t.Errorf("%+v", p)
	}
	if len(got.SignIns) != 1 || got.SignIns[0].User != "ada" || !got.SignIns[0].At.Equal(in.At) || got.SignIns[0].Client != in.Client {
		t.Errorf("%+v", got.SignIns)
	}
	if got, _ := f.next(); len(got.Audit)+len(got.Problems)+len(got.SignIns) != 0 {
		t.Errorf("sent twice: %+v", got)
	}

	execute(t, url, `INSERT INTO audit_log (at, author, action, kind, name)
		SELECT now() - interval '8 days' * (n % 2), 'ada', 'create', 'user', n FROM generate_series(1, 402) n`)
	for _, want := range []int{200, 1} {
		if got, more := f.next(); len(got.Audit) != want || more != (want == 200) {
			t.Errorf("got %d entries, more: %v", len(got.Audit), more)
		}
	}
}

// An entry gets its number before the others see it.
func TestForwardWaitsForTheAuditLog(t *testing.T) {
	url := testdb.New(t)
	f := forwarder{t: t, store: open(t, url)}
	f.next()
	write := func(tx interface {
		Begin(context.Context) (pgx.Tx, error)
	}, name string) pgx.Tx {
		t.Helper()
		begun, err := tx.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := begun.Exec(t.Context(), fmt.Sprintf("INSERT INTO audit_log (author, action, kind, name) VALUES ('ada', 'create', 'user', '%s')", name)); err != nil {
			t.Fatal(err)
		}
		return begun
	}
	var connections [2]*pgx.Conn
	for i := range connections {
		conn, err := pgx.Connect(t.Context(), url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		connections[i] = conn
	}
	slow := write(connections[0], "slow")
	if err := write(connections[1], "fast").Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	committed := make(chan error)
	time.AfterFunc(300*time.Millisecond, func() { committed <- slow.Commit(context.Background()) })
	if got, _ := f.next(); len(got.Audit) != 2 || got.Audit[0].Name != "slow" {
		t.Errorf("%+v", got.Audit)
	}
	if err := <-committed; err != nil {
		t.Error(err)
	}
}

func TestOnlyOneInstanceForwards(t *testing.T) {
	url := testdb.New(t)
	f := forwarder{t: t, store: open(t, url)}
	f.next()
	if err := f.store.AddSignIn(t.Context(), store.SignIn{At: time.Now(), User: "ada"}); err != nil {
		t.Fatal(err)
	}
	other := forwarder{t: t, store: open(t, url)}
	_, err := f.store.Forward(t.Context(), func(context.Context, store.Forwarded) error {
		if got, more := other.next(); len(got.SignIns) != 0 || more {
			t.Errorf("sent twice: %+v", got)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestForwardFailures(t *testing.T) {
	for _, table := range []string{"audit_log", "problems", "sign_ins", "forward_cursor"} {
		url := testdb.New(t)
		s := open(t, url)
		send := func(context.Context, store.Forwarded) error { return nil }
		if table != "forward_cursor" {
			if _, err := s.Forward(t.Context(), send); err != nil {
				t.Fatal(err)
			}
		}
		execute(t, url, "ALTER TABLE "+table+" RENAME TO other")
		if _, err := s.Forward(t.Context(), send); err == nil {
			t.Errorf("%s: no error", table)
		}
	}
}
