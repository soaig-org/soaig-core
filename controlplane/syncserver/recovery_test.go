package syncserver_test

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func TestAPanicOnlyEndsItsCall(t *testing.T) {
	f := startClusters(t)
	costs := &syncpb.Costs{Run: "r1", Sequence: 1, Items: []byte("[]")}

	f.store.set(func(s *fakeStore) { s.panicsIn = "SaveCosts" })
	if err := f.reportCosts(t, "node-1", costs); status.Code(err) != codes.Internal {
		t.Errorf("a call: got %v", err)
	}
	for _, method := range []string{"RegisterCluster", "SaveDataPlane"} { // before the snapshot, then beside it
		f.store.set(func(s *fakeStore) { s.panicsIn = method })
		if err := end(f.join(t, "", "new", "new", "a1")); status.Code(err) != codes.Internal {
			t.Errorf("%s: got %v", method, err)
		}
	}

	f.store.set(func(s *fakeStore) { s.panicsIn = "" })
	if err := f.reportCosts(t, "node-1", costs); err != nil {
		t.Errorf("after the panics: %v", err)
	}
}

// end reads a stream until its error.
func end(s stream) error {
	for {
		if _, err := s.Recv(); err != nil {
			return err
		}
	}
}
