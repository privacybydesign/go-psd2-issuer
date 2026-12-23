package main

import (
	"context"
	"hash/fnv"
	"log/slog"
	"psd2-issuer/credentials"
	"psd2-issuer/enablenow"
	"psd2-issuer/logging"
	"slices"
	"sync"
	"time"
)

const ErrorBankConnection = "error:bank-connection"
const ErrorCategorization = "error:categorization"
const ErrorNoTransactions = "error:no-transactions"
const ErrorTimeout = "error:timeout"
const ErrorEnablenow = "error:enablenow"

// FlowConfig tunes how a session moves from consent to computed credentials.
type FlowConfig struct {
	Engine        string
	Profile       string
	CountryCode   string
	Months        int
	Rounding      int
	MinConfidence float64
	// DeleteConsent removes the enablenow user with its consents (and with
	// them the bank data) once the credentials are computed.
	DeleteConsent bool
	// PollInterval is the minimum time between two enablenow calls for the
	// same session, however often the frontend polls.
	PollInterval time.Duration
	// StepTimeout fails a session that is stuck in one status for too long.
	StepTimeout time.Duration
	// MaxTransientErrors fails a session after this many consecutive failed
	// calls to enablenow.
	MaxTransientErrors int
}

// Flow advances sessions. It holds no state of its own besides a per-session
// lock: every step is driven by the frontend polling the status endpoint, so
// any instance can pick up any session. The one thing that runs in the
// background is Sweep, which cleans up after sessions that were abandoned.
type Flow struct {
	config FlowConfig
	client enablenow.Client
	// users tracks the enablenow users to delete; nil to not track them.
	users UserTracker
	now   func() time.Time
	locks [64]sync.Mutex
}

func NewFlow(config FlowConfig, client enablenow.Client, users UserTracker) *Flow {
	return &Flow{config: config, client: client, users: users, now: time.Now}
}

// lock serializes Advance calls for one session within this instance, so two
// concurrent polls can't both create a categorization job. Sessions are hashed
// onto a fixed set of mutexes to keep memory bounded. Across instances the job
// lookup in startCategorization keeps duplicates unlikely.
func (f *Flow) lock(id string) func() {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	mutex := &f.locks[h.Sum32()%uint32(len(f.locks))]
	mutex.Lock()
	return mutex.Unlock
}

// Advance moves the session forward as far as currently possible and stores
// it. It returns the updated session.
func (f *Flow) Advance(ctx context.Context, storage SessionStorage, id string) (*Session, error) {
	unlock := f.lock(id)
	defer unlock()

	session, err := storage.Get(id)
	if err != nil {
		return nil, err
	}

	if session.Status != StatusAwaitingTransactions && session.Status != StatusCategorizing {
		return session, nil
	}

	now := f.now()
	if now.Sub(session.LastCheckedAt) < f.config.PollInterval {
		return session, nil
	}
	session.LastCheckedAt = now

	if now.Sub(session.StepStartedAt) > f.config.StepTimeout {
		// banks that are still fetching are given up on when others are
		// ready; otherwise the session fails
		if session.Status == StatusAwaitingTransactions && len(session.consentsWithStatus(ConsentReady)) > 0 {
			for i := range session.Consents {
				if session.Consents[i].Status == ConsentPending {
					slog.Warn("bank timed out, continuing without it", "consent", logging.MaskIdentifier(session.Consents[i].Id))
					session.Consents[i].Status = ConsentFailed
				}
			}
		} else {
			slog.Warn("session timed out", "status", session.Status)
			session.fail(ErrorTimeout, now)
			f.cleanup(ctx, session)
			return session, storage.Put(session)
		}
	}

	if err := f.step(ctx, session); err != nil {
		session.TransientErrors++
		slog.Warn("enablenow call failed", "error", err, "attempt", session.TransientErrors, "status", session.Status)
		if session.TransientErrors >= f.config.MaxTransientErrors {
			session.fail(ErrorEnablenow, now)
			f.cleanup(ctx, session)
		}
	} else {
		session.TransientErrors = 0
	}

	return session, storage.Put(session)
}

// step performs the enablenow calls for the current status. A returned error
// is treated as transient; definitive failures are recorded on the session.
func (f *Flow) step(ctx context.Context, session *Session) error {
	if session.Status == StatusAwaitingTransactions {
		if err := f.checkConsents(ctx, session); err != nil {
			return err
		}
		if len(session.consentsWithStatus(ConsentPending)) > 0 {
			return nil
		}
		if len(session.consentsWithStatus(ConsentReady)) == 0 {
			slog.Warn("no bank connection succeeded")
			session.fail(ErrorBankConnection, f.now())
			f.cleanup(ctx, session)
			return nil
		}
		if err := f.startCategorization(ctx, session); err != nil {
			return err
		}
		session.setStatus(StatusCategorizing, f.now())
	}

	if session.Status == StatusCategorizing {
		status, err := f.categorizationStatus(ctx, session)
		if err != nil {
			return err
		}
		switch status {
		case enablenow.JobCompleted:
			return f.computeCredentials(ctx, session)
		case enablenow.JobFailed:
			slog.Warn("categorization job failed", "job", session.JobId)
			session.fail(ErrorCategorization, f.now())
			f.cleanup(ctx, session)
		}
	}
	return nil
}

// categorizationStatus reports whether the transactions of every ready bank
// are categorized: JobCompleted, JobFailed or JobInProgress.
//
// For a job created per user enablenow runs one job per consent and returns
// the id of only one of them, so waiting for that job alone would read the
// other banks' transactions while they are still being categorized. Every
// bank therefore needs a completed job of its own.
func (f *Flow) categorizationStatus(ctx context.Context, session *Session) (string, error) {
	ready := session.consentsWithStatus(ConsentReady)
	if len(ready) < 2 {
		job, err := f.client.GetCategorizationJob(ctx, session.JobId)
		if err != nil {
			return "", err
		}
		return job.Status, nil
	}

	jobs, err := f.client.ListCategorizationJobs(ctx, enablenow.JobFilter{ExternalUserId: session.ExternalUserId})
	if err != nil {
		return "", err
	}
	status := enablenow.JobCompleted
	for _, c := range ready {
		completed, failed, running := false, false, false
		for _, job := range jobs {
			// jobs from before ours lack the other banks as internal accounts
			if slices.Contains(session.PriorJobIds, job.Id) || job.Engine != f.config.Engine || job.Profile != f.config.Profile {
				continue
			}
			// a job without a consent covers every bank of the user
			if job.ConsentId != "" && job.ConsentId != c.Id {
				continue
			}
			switch job.Status {
			case enablenow.JobCompleted:
				completed = true
			case enablenow.JobFailed:
				failed = true
			default:
				running = true
			}
		}
		switch {
		case running:
			status = enablenow.JobInProgress
		case completed:
		case failed:
			return enablenow.JobFailed, nil
		default:
			// the job of this bank is not listed yet
			status = enablenow.JobInProgress
		}
	}
	return status, nil
}

// checkConsents updates the status of every pending consent. A failed bank
// does not fail the session; the flow continues with the other banks.
func (f *Flow) checkConsents(ctx context.Context, session *Session) error {
	for i := range session.Consents {
		c := &session.Consents[i]
		if c.Status != ConsentPending {
			continue
		}
		consent, err := f.client.GetConsent(ctx, c.Id)
		if err != nil {
			return err
		}
		c.ProviderKey = consent.ProviderKey
		switch {
		case consent.IsFailed():
			slog.Warn("bank connection failed", "consent_status", consent.Status, "provider", consent.ProviderKey, "consent", logging.MaskIdentifier(c.Id))
			c.Status = ConsentFailed
			if consent.Status == enablenow.ConsentInvalidated {
				c.Status = ConsentReplaced
			}
		case consent.HasTransactions():
			c.Status = ConsentReady
		}
	}
	// enablenow revokes a consent when the same accounts are connected
	// again; that is only a failure when no later consent of the bank exists
	for i := range session.Consents {
		c := &session.Consents[i]
		if c.Status != ConsentReplaced {
			continue
		}
		c.Status = ConsentFailed
		for _, later := range session.Consents[i+1:] {
			if later.ProviderKey == c.ProviderKey && later.Status != ConsentFailed {
				c.Status = ConsentReplaced
			}
		}
	}
	return nil
}

// startCategorization starts the categorization of all banks that are ready:
// per consent when there is one, so a job auto-started by enablenow can be
// reused, and per user otherwise, with the accounts of all banks as internal.
func (f *Flow) startCategorization(ctx context.Context, session *Session) error {
	ready := session.consentsWithStatus(ConsentReady)

	internalIbans := []string{}
	for _, c := range ready {
		accounts, err := f.client.ListAccounts(ctx, c.Id)
		if err != nil {
			return err
		}
		for _, account := range accounts {
			if iban := credentials.NormalizeIban(account.Iban); iban != "" {
				internalIbans = append(internalIbans, iban)
			}
		}
	}

	req := enablenow.JobRequest{
		Engine:      f.config.Engine,
		Profile:     f.config.Profile,
		CountryCode: f.config.CountryCode,
		MetaData:    &enablenow.JobMetaData{InternalIbans: internalIbans},
	}

	if len(ready) == 1 {
		req.ConsentId = ready[0].Id
		jobs, err := f.client.ListCategorizationJobs(ctx, enablenow.JobFilter{ConsentId: ready[0].Id})
		if err != nil {
			return err
		}
		for _, job := range jobs {
			if job.Engine == f.config.Engine && job.Profile == f.config.Profile && job.Status != enablenow.JobFailed {
				slog.Info("reusing categorization job", "job", job.Id, "job_status", job.Status)
				session.JobId = job.Id
				return nil
			}
		}
	} else {
		req.UserId = session.UserId
		// Jobs that exist already (auto-started per consent) do not know the
		// accounts of the other banks, so they are not waited for.
		jobs, err := f.client.ListCategorizationJobs(ctx, enablenow.JobFilter{ExternalUserId: session.ExternalUserId})
		if err != nil {
			return err
		}
		session.PriorJobIds = nil
		for _, job := range jobs {
			session.PriorJobIds = append(session.PriorJobIds, job.Id)
		}
	}

	job, err := f.client.CreateCategorizationJob(ctx, req)
	if err != nil {
		return err
	}
	slog.Info("created categorization job", "job", job.Id, "banks", len(ready))
	session.JobId = job.Id
	return nil
}

func (f *Flow) computeCredentials(ctx context.Context, session *Session) error {
	opts := credentials.Options{
		Months:        f.config.Months,
		Rounding:      f.config.Rounding,
		MinConfidence: f.config.MinConfidence,
		Now:           f.now(),
	}
	from, to := credentials.Window(opts)

	var banks []credentials.Bank
	total := 0
	for _, c := range session.consentsWithStatus(ConsentReady) {
		transactions, err := f.client.ListTransactions(ctx, c.Id, from, to)
		if err != nil {
			return err
		}
		accounts, err := f.client.ListAccounts(ctx, c.Id)
		if err != nil {
			return err
		}
		if uncategorized := countUncategorized(transactions); uncategorized > 0 {
			// some are normal; (nearly) all means the job missed this bank
			slog.Warn("transactions of a bank were not categorized", "provider", c.ProviderKey, "uncategorized", uncategorized, "transactions", len(transactions), "job", session.JobId)
		}
		total += len(transactions)
		banks = append(banks, credentials.Bank{ProviderKey: c.ProviderKey, Accounts: accounts, Transactions: transactions})
	}

	if total == 0 {
		session.fail(ErrorNoTransactions, f.now())
		f.cleanup(ctx, session)
		return nil
	}

	analysis := credentials.Analyse(banks, opts)
	session.Credentials = analysis.Credentials
	if session.Inspect {
		// kept with the session only, because the user asked to see them
		session.Transactions = analysis.Transactions
	}
	session.setStatus(StatusReady, f.now())
	slog.Info("computed credentials", "banks", len(banks), "transactions", total)
	f.cleanup(ctx, session)
	return nil
}

func countUncategorized(transactions []enablenow.Transaction) int {
	n := 0
	for _, tx := range transactions {
		if tx.E1() == "" {
			n++
		}
	}
	return n
}

// UserTracker remembers which enablenow users still have to be deleted.
type UserTracker interface {
	TrackUser(userId string, deadline time.Time) error
	UntrackUser(userId string) error
	DueUsers(now time.Time) ([]string, error)
}

// UserGracePeriod is how long after its session expired an enablenow user is
// deleted by Sweep at the latest.
const UserGracePeriod = time.Minute

// track makes sure the session's enablenow user is deleted even when the
// session is abandoned: Sweep deletes it once the session has expired.
func (f *Flow) track(session *Session) {
	if !f.config.DeleteConsent || f.users == nil || session.UserId == "" {
		return
	}
	if err := f.users.TrackUser(session.UserId, session.CreatedAt.Add(SessionTTL+UserGracePeriod)); err != nil {
		slog.Error("failed to track enablenow user", "error", err, "user", logging.MaskIdentifier(session.UserId))
	}
}

// Sweep deletes the enablenow users of sessions that expired without being
// finished or cancelled, and with them their consents and bank data. It
// returns how many users it deleted.
func (f *Flow) Sweep(ctx context.Context) int {
	if f.users == nil {
		return 0
	}
	due, err := f.users.DueUsers(f.now())
	if err != nil {
		slog.Error("failed to list enablenow users to delete", "error", err)
		return 0
	}
	deleted := 0
	for _, userId := range due {
		if err := f.client.DeleteUser(ctx, userId); err != nil && !enablenow.IsNotFound(err) {
			// stays tracked, so the next sweep tries again
			slog.Error("failed to delete enablenow user of an abandoned session", "error", err, "user", logging.MaskIdentifier(userId))
			continue
		}
		if err := f.users.UntrackUser(userId); err != nil {
			slog.Error("failed to untrack enablenow user", "error", err)
		}
		slog.Info("deleted enablenow user of an abandoned session", "user", logging.MaskIdentifier(userId))
		deleted++
	}
	return deleted
}

// cleanup deletes the enablenow user, and with it every consent and all bank
// data, once it is no longer needed, so the bank data does not outlive the
// issuance flow.
func (f *Flow) cleanup(ctx context.Context, session *Session) {
	if !f.config.DeleteConsent || session.UserId == "" {
		return
	}
	if err := f.client.DeleteUser(ctx, session.UserId); err != nil && !enablenow.IsNotFound(err) {
		// it stays tracked, so Sweep tries again
		slog.Error("failed to delete enablenow user", "error", err, "user", logging.MaskIdentifier(session.UserId))
		return
	}
	if f.users != nil {
		if err := f.users.UntrackUser(session.UserId); err != nil {
			slog.Error("failed to untrack enablenow user", "error", err)
		}
	}
	slog.Info("deleted enablenow user", "user", logging.MaskIdentifier(session.UserId))
}
