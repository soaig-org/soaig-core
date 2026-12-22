package password

import (
	"context"
	"testing"
	"time"
)

func TestChecksWaitForASlot(t *testing.T) {
	hash := Hash("right")
	for range cap(slots) {
		slots <- struct{}{}
	}
	gone, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if Matches(gone, hash, "right") {
		t.Error("a password was checked without a slot")
	}
	<-slots
	if !Matches(t.Context(), hash, "right") {
		t.Error("a free slot was not used")
	}
	for range cap(slots) - 1 {
		<-slots
	}
}
