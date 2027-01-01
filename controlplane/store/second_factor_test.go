package store_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/controlplane/totp"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

var inTenMinutes = time.Now().Add(10 * time.Minute)

// withKeys opens the store with the keys of a file.
func withKeys(t *testing.T, url string, file []byte) *store.Store {
	t.Helper()
	s := open(t, url)
	keys, err := keyring.Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseKeys(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
	return s
}

func challenge(t *testing.T, s *store.Store, hash string, secret []byte) {
	t.Helper()
	if err := s.OpenChallenge(t.Context(), store.Challenge{Hash: hash, User: "ada", Secret: secret, ExpiresAt: inTenMinutes}); err != nil {
		t.Fatal(err)
	}
}

// give answers a challenge at a moment, with the code of this moment.
func give(t *testing.T, s *store.Store, hash string, secret []byte, now time.Time) error {
	t.Helper()
	a := store.Answer{Hash: hash, Code: totp.Code(secret, now.Unix()/30), Now: now}
	_, err := s.AnswerChallenge(t.Context(), a, store.Session{Hash: "session of " + hash, ExpiresAt: inTenMinutes})
	return err
}

func adaWithAnApp(t *testing.T, s *store.Store, now time.Time) (secret []byte) {
	t.Helper()
	if _, err := s.CreateUser(t.Context(), "ada", store.Profile{}, store.Rights{}, "x"); err != nil {
		t.Fatal(err)
	}
	secret = totp.NewSecret()
	challenge(t, s, "setup", secret)
	if err := give(t, s, "setup", secret, now); err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestAuthenticatorsFollowTheEncryptionKeys(t *testing.T) {
	url, before, after, now := testdb.New(t), keyring.Generate(), keyring.Generate(), time.Now()
	secret := adaWithAnApp(t, withKeys(t, url, before), now)
	withKeys(t, url, slices.Concat(after, before))
	s := withKeys(t, url, after)
	challenge(t, s, "after", nil)
	if err := give(t, s, "after", secret, now.Add(time.Minute)); err != nil {
		t.Errorf("the new key does not replace the other: %v", err)
	}
	s = withKeys(t, url, before)
	challenge(t, s, "lost", nil)
	if err := give(t, s, "lost", secret, now.Add(2*time.Minute)); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
	if err := open(t, url).OpenChallenge(t.Context(), store.Challenge{Hash: "x", User: "ada", Secret: secret}); !errors.Is(err, store.ErrNoEncryptionKey) {
		t.Errorf("got %v", err)
	}
}

func TestWrongCodesTakeLongerAndLonger(t *testing.T) {
	url, now := testdb.New(t), time.Now()
	s := withKeys(t, url, keyring.Generate())
	secret := adaWithAnApp(t, s, now)
	challenge(t, s, "c", nil)
	other, now := totp.NewSecret(), now.Add(time.Minute)
	for wrong := range 14 {
		if err := give(t, s, "c", other, now); !errors.Is(err, store.ErrWrongCode) {
			t.Fatalf("attempt %d: %v", wrong+1, err)
		}
		minutes := number(t, url, "SELECT ceil(greatest(0, extract(epoch FROM codes_after - now())) / 60)::int FROM users")
		want := 0
		if wrong >= 4 {
			want = min(60, 1<<(wrong-4))
		}
		if minutes != want {
			t.Errorf("after %d wrong codes, the wait is %d minutes, not %d", wrong+1, minutes, want)
		}
		if want > 0 {
			if err := give(t, s, "c", secret, now); !errors.Is(err, store.ErrTooManyCodes) {
				t.Errorf("the wait is not respected: %v", err)
			}
		}
		execute(t, url, "UPDATE users SET codes_after = now() WHERE codes_after > now()")
	}
	if err := give(t, s, "c", secret, now); err != nil {
		t.Fatal(err)
	}
	if left := number(t, url, "SELECT wrong_codes FROM users"); left != 0 {
		t.Errorf("%d wrong codes stay", left)
	}
}

func TestAPasswordEndsItsChallenges(t *testing.T) {
	url, now := testdb.New(t), time.Now()
	s := withKeys(t, url, keyring.Generate())
	secret := adaWithAnApp(t, s, now)
	challenge(t, s, "old", nil)
	if err := s.ChangePassword(t.Context(), "ada", "y", ""); err != nil {
		t.Fatal(err)
	}
	if err := give(t, s, "old", secret, now.Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
	challenge(t, s, "late", nil)
	execute(t, url, "UPDATE challenges SET expires_at = now()")
	if err := give(t, s, "late", secret, now.Add(time.Minute)); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

// Nothing is half done when the database fails.
func TestSecondFactorOnABrokenDatabase(t *testing.T) {
	url, now := testdb.New(t), time.Now()
	s := withKeys(t, url, keyring.Generate())
	secret := adaWithAnApp(t, s, now)
	challenge(t, s, "c", nil)
	execute(t, url, "ALTER TABLE audit_log RENAME TO lost")
	if err := s.ResetAuthenticator(t.Context(), "ada"); err == nil {
		t.Error("a reset leaves no trace")
	}
	if err := s.PutSecondFactor(t.Context(), []store.Factor{store.FactorEmail}, ""); err == nil {
		t.Error("a change leaves no trace")
	}
	execute(t, url, "ALTER TABLE authenticators RENAME TO lost_too")
	if err := give(t, s, "c", secret, now.Add(time.Minute)); err == nil {
		t.Error("nothing was checked")
	}
	execute(t, url, "ALTER TABLE challenges RENAME TO lost_as_well")
	if err := s.ResetAuthenticator(t.Context(), "ada"); err == nil {
		t.Error("nothing was removed")
	}
	if err := s.OpenChallenge(t.Context(), store.Challenge{Hash: "x", User: "ada", ExpiresAt: inTenMinutes}); err == nil {
		t.Error("nothing was kept")
	}
	execute(t, url, "DROP TABLE second_factor")
	if err := s.PutSecondFactor(t.Context(), nil, ""); err == nil {
		t.Error("nothing was changed")
	}
}
