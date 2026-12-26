package store

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/totp"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

const (
	// maxEmailCodes limits the emails that wait for an answer, for each user.
	maxEmailCodes = 5
	// freeWrongCodes is how many wrong codes in a row cost nothing. Then each one doubles the
	// wait: a million codes are too many to try, even with the password.
	freeWrongCodes = 5
	recoveryCodes  = 10
	// recoveryLength gives 80 bits, that nobody can guess from a hash.
	recoveryLength = 16
)

// Challenge is what a user must answer, once their password is right.
type Challenge struct {
	Hash, User string
	// Email is sent with a code, and EmailProof tells the right one. Nil when the code comes
	// from an application.
	Email      *Email
	EmailProof string
	// Secret is the one of the application to add. Nil when the user already has it.
	Secret    []byte
	ExpiresAt time.Time
}

// Answer is what a user gives to a challenge.
type Answer struct {
	Hash string
	// Code comes from an application, and Proof is what EmailProof must be.
	Code, Proof string
	Now         time.Time
}

// Answered is who answered, right or wrong. It holds the recovery codes when they have just
// added an application.
type Answered struct {
	User          string
	RecoveryCodes []string
}

// Session is one to open.
type Session struct {
	Hash      string
	ExpiresAt time.Time
}

func ownerOfChallenge(hash string) string     { return "challenge/" + hash }
func ownerOfAuthenticator(user string) string { return "authenticator/" + user }

// OpenChallenge keeps a challenge, and sends its email. It returns ErrTooManyEmails when the
// user did not answer the last ones.
func (s *Store) OpenChallenge(ctx context.Context, c Challenge) error {
	var sealed []byte
	if c.Secret != nil {
		if s.keys == nil {
			return ErrNoEncryptionKey
		}
		sealed = s.keys.Seal(c.Secret, ownerOfChallenge(c.Hash))
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The user is locked: two requests at once count each other.
		if _, err := lockUser(ctx, tx, c.User); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		batch.Queue("DELETE FROM challenges WHERE expires_at <= now()")
		if c.Email != nil {
			var waiting int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM challenges
				WHERE user_name = $1 AND email_proof IS NOT NULL AND expires_at > now()`, c.User).Scan(&waiting)
			if err != nil {
				return err
			}
			if waiting >= maxEmailCodes {
				return ErrTooManyEmails
			}
			queueEmail(batch, *c.Email)
		}
		batch.Queue("INSERT INTO challenges (hash, user_name, email_proof, private_key, expires_at) VALUES ($1, $2, nullif($3, ''), $4, $5)",
			c.Hash, c.User, c.EmailProof, sealed, c.ExpiresAt)
		return tx.SendBatch(ctx, batch).Close()
	})
}

// AnswerChallenge opens the session of the user who gives the right code. It returns
// ErrNotFound for a challenge that has expired, and ErrWrongCode or ErrTooManyCodes for a code that is not read.
func (s *Store) AnswerChallenge(ctx context.Context, a Answer, session Session) (Answered, error) {
	return s.answer(ctx, a, func(tx pgx.Tx, p pendingChallenge) error {
		return openSession(ctx, tx, p.user, session.Hash, session.ExpiresAt)
	})
}

// ReplaceAuthenticator adds the application of a user who is already signed in.
func (s *Store) ReplaceAuthenticator(ctx context.Context, user string, a Answer) ([]string, error) {
	answered, err := s.answer(ctx, a, func(_ pgx.Tx, p pendingChallenge) error {
		if p.user != user || p.sealed == nil {
			return ErrNotFound
		}
		return nil
	})
	return answered.RecoveryCodes, err
}

// pendingChallenge is a row, with what its user got wrong before.
type pendingChallenge struct {
	user       string
	emailProof string
	sealed     []byte
	mustWait   bool
}

// answer checks a code, then lets accept refuse it before anything is saved.
func (s *Store) answer(ctx context.Context, a Answer, accept func(pgx.Tx, pendingChallenge) error) (answered Answered, err error) {
	wrong := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := lockChallenge(ctx, tx, a.Hash)
		if err != nil {
			return err
		}
		answered.User = p.user
		if p.mustWait {
			return ErrTooManyCodes
		}
		answered.RecoveryCodes, err = s.prove(WithAuthor(ctx, p.user), tx, p, a)
		if errors.Is(err, ErrWrongCode) {
			wrong = true
			return countWrongCode(ctx, tx, p.user)
		}
		if err != nil {
			return err
		}
		if err := accept(tx, p); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		batch.Queue("DELETE FROM challenges WHERE hash = $1", a.Hash)
		batch.Queue("UPDATE users SET wrong_codes = 0 WHERE name = $1", p.user)
		return tx.SendBatch(ctx, batch).Close()
	})
	if err == nil && wrong {
		return answered, ErrWrongCode
	}
	return answered, err
}

// lockChallenge locks the user too: the codes that they give at the same time are all counted.
func lockChallenge(ctx context.Context, tx pgx.Tx, hash string) (pendingChallenge, error) {
	var p pendingChallenge
	err := tx.QueryRow(ctx, `SELECT user_name, coalesce(email_proof, ''), private_key, codes_after > now()
		FROM challenges JOIN users ON name = user_name WHERE hash = $1 AND expires_at > now() FOR UPDATE`, hash).
		Scan(&p.user, &p.emailProof, &p.sealed, &p.mustWait)
	return one(p, err)
}

func countWrongCode(ctx context.Context, tx pgx.Tx, user string) error {
	_, err := tx.Exec(ctx, `UPDATE users SET wrong_codes = wrong_codes + 1,
		codes_after = CASE WHEN wrong_codes + 1 < $2 THEN codes_after
			ELSE now() + interval '1 minute' * least(60, power(2, least(wrong_codes + 1 - $2, 6))) END
		WHERE name = $1`, user, freeWrongCodes)
	return err
}

// prove returns ErrWrongCode unless the answer is right.
func (s *Store) prove(ctx context.Context, tx pgx.Tx, p pendingChallenge, a Answer) (recovery []string, err error) {
	switch {
	case p.sealed != nil:
		return s.addAuthenticator(ctx, tx, p, a)
	case p.emailProof != "":
		if subtle.ConstantTimeCompare([]byte(p.emailProof), []byte(a.Proof)) != 1 {
			return nil, ErrWrongCode
		}
		return nil, nil
	default:
		return nil, s.useAuthenticator(ctx, tx, p.user, a)
	}
}

// addAuthenticator saves an application once it gives a right code, and returns the recovery codes.
func (s *Store) addAuthenticator(ctx context.Context, tx pgx.Tx, p pendingChallenge, a Answer) ([]string, error) {
	secret, err := s.openSecret(p.sealed, ownerOfChallenge(a.Hash))
	if err != nil {
		return nil, err
	}
	step, valid := totp.Check(secret, digitsOf(a.Code), a.Now)
	if !valid {
		return nil, ErrWrongCode
	}
	codes, hashes := newRecoveryCodes()
	_, err = tx.Exec(ctx, `INSERT INTO authenticators (user_name, private_key, last_step, recovery_codes) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_name) DO UPDATE SET private_key = $2, last_step = $3, recovery_codes = $4`,
		p.user, s.keys.Seal(secret, ownerOfAuthenticator(p.user)), step, hashes)
	if err != nil {
		return nil, err
	}
	return codes, recordFactorOf(ctx, tx, p.user, changes{Authenticator: true})
}

// useAuthenticator accepts a code of the application or a recovery code, each one once.
func (s *Store) useAuthenticator(ctx context.Context, tx pgx.Tx, user string, a Answer) error {
	var sealed []byte
	var lastStep int64
	var recovery []string
	err := tx.QueryRow(ctx, "SELECT private_key, last_step, recovery_codes FROM authenticators WHERE user_name = $1", user).
		Scan(&sealed, &lastStep, &recovery)
	if _, err = one(user, err); err != nil {
		return err
	}
	secret, err := s.openSecret(sealed, ownerOfAuthenticator(user))
	if err != nil {
		return err
	}
	if step, valid := totp.Check(secret, digitsOf(a.Code), a.Now); valid && step > lastStep {
		_, err := tx.Exec(ctx, "UPDATE authenticators SET last_step = $2 WHERE user_name = $1", user, step)
		return err
	}
	hash := hashRecoveryCode(a.Code)
	if !slices.Contains(recovery, hash) {
		return ErrWrongCode
	}
	if _, err := tx.Exec(ctx, "UPDATE authenticators SET recovery_codes = array_remove(recovery_codes, $2) WHERE user_name = $1", user, hash); err != nil {
		return err
	}
	return recordFactorOf(ctx, tx, user, changes{RecoveryCode: true})
}

func recordFactorOf(ctx context.Context, tx pgx.Tx, name string, changed changes) error {
	user, err := lockUser(ctx, tx, name)
	if err != nil {
		return err
	}
	return recordFactor(ctx, tx, user, changed)
}

// openSecret returns ErrNoEncryptionKey when no key opens the secret any more.
func (s *Store) openSecret(sealed []byte, owner string) ([]byte, error) {
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	secret, err := s.keys.Open(sealed, owner)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoEncryptionKey, err)
	}
	return secret, nil
}

// digitsOf removes the spaces that the applications show in the middle of a code.
func digitsOf(code string) string { return strings.ReplaceAll(code, " ", "") }

func newRecoveryCodes() (codes, hashes []string) {
	for range recoveryCodes {
		text := rand.Text()[:recoveryLength]
		code := strings.Join([]string{text[:4], text[4:8], text[8:12], text[12:]}, "-")
		codes, hashes = append(codes, code), append(hashes, hashRecoveryCode(code))
	}
	return codes, hashes
}

// hashRecoveryCode accepts what people make of a code when they copy it.
func hashRecoveryCode(code string) string {
	return apikey.Hash(strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code)))
}
