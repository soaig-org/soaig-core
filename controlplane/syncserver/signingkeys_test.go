package syncserver_test

import (
	"bytes"
	"testing"
)

func TestSigningKeysComeFirst(t *testing.T) {
	f := start(t, true)
	s := f.connect(t, nil).(configured).stream
	// Even to a gateway that has the last snapshot.
	send(t, s, hello(1))
	message, err := s.Recv()
	if err != nil {
		t.Fatal(err)
	}
	announced := message.GetSigningKeys()
	keys, signatures := signer.Announce()
	if !bytes.Equal(announced.GetKeys(), keys) || len(announced.GetSignatures()) != 1 || !bytes.Equal(announced.GetSignatures()[0], signatures[0]) {
		t.Errorf("got %v", message)
	}
}
