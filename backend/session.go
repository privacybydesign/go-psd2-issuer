package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"psd2-issuer/credentials"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Session statuses, in the order a successful flow goes through them.
const (
	// StatusAwaitingConsent: the user is connecting banks through the
	// enablenow AppScreen, one consent per bank, until they continue.
	StatusAwaitingConsent = "awaiting_consent"
	// StatusAwaitingTransactions: the user is done connecting banks,
	// enablenow is fetching the transactions from the banks.
	StatusAwaitingTransactions = "awaiting_transactions"
	// StatusCategorizing: a categorization job is running.
	StatusCategorizing = "categorizing"
	// StatusReady: the credentials are computed and can be issued.
	StatusReady = "ready"
	// StatusFailed: the flow failed, see Session.Error.
	StatusFailed = "failed"
	// StatusVerifying: a demo verifier session, see Session.Verification.
	// The issuance flow never enters or leaves it.
	StatusVerifying = "verifying"
)

// Statuses of a single consent (bank) within a session.
const (
	// ConsentPending: enablenow is still fetching the transactions.
	ConsentPending = "pending"
	// ConsentReady: the transactions are fetched.
	ConsentReady = "ready"
	// ConsentFailed: the bank connection failed; the flow continues with the
	// other banks.
	ConsentFailed = "failed"
	// ConsentReplaced: the bank was connected again, and enablenow revoked
	// this earlier consent.
	ConsentReplaced = "replaced"
)

// MaxBanks bounds the number of banks one session can connect.
const MaxBanks = 5

// SessionConsent is one bank connected in a session.
type SessionConsent struct {
	Id          string `json:"id"`
	ProviderKey string `json:"provider_key,omitempty"`
	Status      string `json:"status"`
}

// SessionTTL bounds how long a session, including the computed credential
// values and the transactions a user chose to inspect, is kept.
const SessionTTL = 30 * time.Minute

var ErrSessionNotFound = errors.New("session not found")

type Session struct {
	Id string `json:"id"`
	// State is the anti-CSRF value passed through the AppScreen and checked
	// when the consent id comes back.
	State  string `json:"state"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// UserId is the enablenow user all consents of the session are linked
	// to, so the banks can be categorized together.
	UserId         string           `json:"user_id,omitempty"`
	ExternalUserId string           `json:"external_user_id,omitempty"`
	Consents       []SessionConsent `json:"consents,omitempty"`
	JobId          string           `json:"job_id,omitempty"`
	// PriorJobIds are the jobs the user had before the session started
	// categorizing several banks; they are not waited for.
	PriorJobIds []string                 `json:"prior_job_ids,omitempty"`
	Credentials []credentials.Credential `json:"credentials,omitempty"`
	// Inspect is set when the user chose to see how the transactions were
	// classified. Only then Transactions is kept, for as long as the session
	// lives; without it no transaction is ever stored here.
	Inspect      bool                     `json:"inspect,omitempty"`
	Transactions []credentials.Classified `json:"transactions,omitempty"`
	CreatedAt    time.Time                `json:"created_at"`
	// StepStartedAt is when the current status was entered, used to time
	// out flows that never complete.
	StepStartedAt time.Time `json:"step_started_at"`
	// LastCheckedAt is when enablenow was last polled for this session.
	LastCheckedAt time.Time `json:"last_checked_at"`
	// TransientErrors counts consecutive failed calls to enablenow.
	TransientErrors int `json:"transient_errors,omitempty"`
	// Verification is set on demo verifier sessions only.
	Verification *Verification `json:"verification,omitempty"`
}

func NewSession(now time.Time) *Session {
	return &Session{
		Id:            rand.Text(),
		State:         rand.Text(),
		Status:        StatusAwaitingConsent,
		CreatedAt:     now,
		StepStartedAt: now,
	}
}

func (s *Session) setStatus(status string, now time.Time) {
	s.Status = status
	s.StepStartedAt = now
	s.TransientErrors = 0
}

func (s *Session) fail(errorCode string, now time.Time) {
	s.setStatus(StatusFailed, now)
	s.Error = errorCode
}

func (s *Session) hasConsent(id string) bool {
	for _, c := range s.Consents {
		if c.Id == id {
			return true
		}
	}
	return false
}

// consentsWithStatus returns the session's consents with the given status.
func (s *Session) consentsWithStatus(status string) []SessionConsent {
	var consents []SessionConsent
	for _, c := range s.Consents {
		if c.Status == status {
			consents = append(consents, c)
		}
	}
	return consents
}

// SessionStorage must be safe for concurrent use.
type SessionStorage interface {
	// Get returns ErrSessionNotFound when there is no (unexpired) session.
	Get(id string) (*Session, error)
	Put(session *Session) error
	Delete(id string) error

	// TrackUser remembers an enablenow user that has to be deleted at the
	// deadline at the latest, so a session that is abandoned leaves no bank
	// connection behind. UntrackUser forgets it once it is deleted.
	TrackUser(userId string, deadline time.Time) error
	UntrackUser(userId string) error
	// DueUsers returns the tracked users whose deadline has passed.
	DueUsers(now time.Time) ([]string, error)
}

// ------------------------------------------------------------------------------

type InMemorySessionStorage struct {
	mutex    sync.Mutex
	sessions map[string]inMemorySession
	users    map[string]time.Time
	now      func() time.Time
}

type inMemorySession struct {
	data   []byte
	expiry time.Time
}

func NewInMemorySessionStorage() *InMemorySessionStorage {
	return &InMemorySessionStorage{sessions: map[string]inMemorySession{}, users: map[string]time.Time{}, now: time.Now}
}

func (s *InMemorySessionStorage) Get(id string) (*Session, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	entry, ok := s.sessions[id]
	if !ok || s.now().After(entry.expiry) {
		delete(s.sessions, id)
		return nil, ErrSessionNotFound
	}
	var session Session
	if err := json.Unmarshal(entry.data, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (s *InMemorySessionStorage) Put(session *Session) error {
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	// drop expired sessions so the map cannot grow without bound
	now := s.now()
	for id, entry := range s.sessions {
		if now.After(entry.expiry) {
			delete(s.sessions, id)
		}
	}
	s.sessions[session.Id] = inMemorySession{data: data, expiry: session.CreatedAt.Add(SessionTTL)}
	return nil
}

func (s *InMemorySessionStorage) Delete(id string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.sessions, id)
	return nil
}

func (s *InMemorySessionStorage) TrackUser(userId string, deadline time.Time) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.users[userId] = deadline
	return nil
}

func (s *InMemorySessionStorage) UntrackUser(userId string) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.users, userId)
	return nil
}

func (s *InMemorySessionStorage) DueUsers(now time.Time) ([]string, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	var due []string
	for userId, deadline := range s.users {
		if !deadline.After(now) {
			due = append(due, userId)
		}
	}
	return due, nil
}

// ------------------------------------------------------------------------------

type RedisSessionStorage struct {
	client    *redis.Client
	namespace string
}

func NewRedisSessionStorage(client *redis.Client, namespace string) *RedisSessionStorage {
	return &RedisSessionStorage{client: client, namespace: namespace}
}

func (s *RedisSessionStorage) key(id string) string {
	return fmt.Sprintf("%s:session:%s", s.namespace, id)
}

func (s *RedisSessionStorage) Get(id string) (*Session, error) {
	data, err := s.client.Get(context.Background(), s.key(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, ErrSessionNotFound
	}
	if err != nil {
		return nil, err
	}
	var session Session
	if err := json.Unmarshal(data, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (s *RedisSessionStorage) Put(session *Session) error {
	data, err := json.Marshal(session)
	if err != nil {
		return err
	}
	ttl := time.Until(session.CreatedAt.Add(SessionTTL))
	if ttl <= 0 {
		return s.Delete(session.Id)
	}
	return s.client.Set(context.Background(), s.key(session.Id), data, ttl).Err()
}

func (s *RedisSessionStorage) Delete(id string) error {
	return s.client.Del(context.Background(), s.key(id)).Err()
}

// usersKey is a sorted set of enablenow user ids, scored by their deadline.
func (s *RedisSessionStorage) usersKey() string {
	return fmt.Sprintf("%s:users-to-delete", s.namespace)
}

func (s *RedisSessionStorage) TrackUser(userId string, deadline time.Time) error {
	return s.client.ZAdd(context.Background(), s.usersKey(), redis.Z{Score: float64(deadline.Unix()), Member: userId}).Err()
}

func (s *RedisSessionStorage) UntrackUser(userId string) error {
	return s.client.ZRem(context.Background(), s.usersKey(), userId).Err()
}

func (s *RedisSessionStorage) DueUsers(now time.Time) ([]string, error) {
	return s.client.ZRangeArgs(context.Background(), redis.ZRangeArgs{
		Key: s.usersKey(), ByScore: true, Start: "-inf", Stop: fmt.Sprint(now.Unix()),
	}).Result()
}
