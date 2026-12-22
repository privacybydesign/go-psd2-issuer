// Package credentials turns E1-categorized bank transactions into a set of
// Yivi credentials that mirror the E1 data model: one credential per E1
// top-level group (income, housing, subsidy, loan, ...) with one attribute
// per E1 category code. The definitions live in definitions.json.
//
// Every amount is the signed net monthly average in whole euros over the full
// calendar months in the analysis period, rounded to Options.Rounding:
// positive means received, negative means paid.
package credentials

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"psd2-issuer/enablenow"
)

// BankAccount is the key of the credential that is issued once per account.
const BankAccount = "bankaccount"

// Credential is one credential instance ready to be issued.
type Credential struct {
	Key        string            `json:"key"`
	Attributes map[string]string `json:"attributes"`
}

type Options struct {
	// Months is the length of the analysis window in full calendar months.
	Months int
	// Rounding rounds every amount to a multiple of this many euros.
	Rounding int
	// MinConfidence ignores categorizations with a lower confidence score.
	MinConfidence float64
	// Now is the moment of analysis; the window ends at the start of its month.
	Now time.Time
}

// Window returns the analysis window [from, to): the last opts.Months full
// calendar months before opts.Now.
func Window(opts Options) (from, to time.Time) {
	now := opts.Now.UTC()
	to = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	from = to.AddDate(0, -opts.Months, 0)
	return from, to
}

// Bank holds the accounts and transactions of one consent.
type Bank struct {
	// ProviderKey identifies the bank, e.g. RABONL2U.
	ProviderKey  string
	Accounts     []enablenow.Account
	Transactions []enablenow.Transaction
}

// Reasons a transaction is left out of the credentials.
const (
	// ExcludedForeignCurrency: the amount is not in euros.
	ExcludedForeignCurrency = "foreign_currency"
	// ExcludedOwnTransfer: money moved between the user's own banks.
	ExcludedOwnTransfer = "own_transfer"
	// ExcludedUncategorized: the E1 engine gave the transaction no category.
	ExcludedUncategorized = "uncategorized"
	// ExcludedLowConfidence: the category is below Options.MinConfidence.
	ExcludedLowConfidence = "low_confidence"
	// ExcludedBeforePeriod: booked before the period every bank covers.
	ExcludedBeforePeriod = "before_period"
	// ExcludedNoAttribute: the E1 code has no attribute in the definitions
	// (internal.other, corporate codes).
	ExcludedNoAttribute = "no_attribute"
)

// Classified is one transaction as the user can inspect it: how E1
// categorized it and where it ended up in the credentials.
type Classified struct {
	// Date is the booking date, as YYYY-MM-DD.
	Date        string  `json:"date"`
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency,omitempty"`
	Description string  `json:"description,omitempty"`
	Counterpart string  `json:"counterpart,omitempty"`
	// Bank is the provider key of the bank, Account the IBAN of the account
	// the transaction is on.
	Bank    string `json:"bank,omitempty"`
	Account string `json:"account,omitempty"`
	// Category is the E1 category code, empty when E1 gave none.
	Category   string  `json:"category,omitempty"`
	Confidence float64 `json:"confidence,omitempty"`
	// Credential and Attribute say which attribute the amount is counted in;
	// both are empty when Excluded says why it is not counted.
	Credential string `json:"credential,omitempty"`
	Attribute  string `json:"attribute,omitempty"`
	Excluded   string `json:"excluded,omitempty"`
}

// Analysis is the outcome of analysing the banks of one user.
type Analysis struct {
	Credentials []Credential
	// Transactions lists every transaction in the analysis window, newest
	// first, with how it was counted.
	Transactions []Classified
}

// Compute derives all credentials from the accounts and transactions of one
// or more banks of the same user, see Analyse.
func Compute(banks []Bank, opts Options) []Credential {
	return Analyse(banks, opts).Credentials
}

// Analyse derives all credentials from the accounts and transactions of one
// or more banks of the same user, and reports per transaction how it was
// counted. Transactions outside the window are ignored; those in a foreign
// currency or without an E1 category are not counted, nor are E1 codes that
// are not in the definitions (internal.other, corporate codes) and transfers
// between the user's accounts at different banks.
func Analyse(banks []Bank, opts Options) Analysis {
	if opts.Months <= 0 {
		opts.Months = 12
	}
	if opts.Rounding <= 0 {
		opts.Rounding = 1
	}

	p := newPeriod(banks, opts)
	months := float64(p.months)

	var creds []Credential
	for _, def := range Defs.Credentials {
		if def.E1Group == "" {
			continue
		}
		attrs := map[string]string{
			"months":      fmt.Sprint(p.months),
			"periodstart": p.start.Format("2006-01-02"),
			"periodend":   p.end.AddDate(0, 0, -1).Format("2006-01-02"),
		}
		for _, attr := range def.Attributes {
			attrs[attr.Id] = roundAmount(p.totals[attr.E1]/months, opts.Rounding)
		}
		creds = append(creds, Credential{Key: def.Key, Attributes: attrs})
	}

	// one bank account credential per account with an IBAN
	seen := map[string]bool{}
	for _, bank := range banks {
		for _, account := range bank.Accounts {
			iban := NormalizeIban(account.Iban)
			if iban == "" || seen[iban] {
				continue
			}
			seen[iban] = true
			creds = append(creds, Credential{Key: BankAccount, Attributes: map[string]string{
				"iban":          iban,
				"accountholder": strings.TrimSpace(account.AccountHolder),
				"bank":          bank.ProviderKey,
			}})
		}
	}

	return Analysis{Credentials: creds, Transactions: p.transactions}
}

// period is the part of the analysis window covered by the bank history.
type period struct {
	start, end time.Time
	months     int
	// totals sums the amounts per E1 category code.
	totals map[string]float64
	// transactions holds every transaction in the window, newest first.
	transactions []Classified
}

// attributeOf maps an E1 category code to the credential and attribute it is
// summed into.
var attributeOf = func() map[string][2]string {
	m := map[string][2]string{}
	for _, def := range Defs.Credentials {
		for _, attr := range def.Attributes {
			if attr.E1 != "" {
				m[attr.E1] = [2]string{def.Key, attr.Id}
			}
		}
	}
	return m
}()

func newPeriod(banks []Bank, opts Options) *period {
	from, to := Window(opts)

	// which bank each of the user's accounts is at
	bankOf := map[string]int{}
	for i, bank := range banks {
		for _, account := range bank.Accounts {
			if iban := NormalizeIban(account.Iban); iban != "" {
				bankOf[iban] = i
			}
		}
	}

	type dated struct {
		date time.Time
		bank int
		tx   enablenow.Transaction
	}
	var inWindow []dated
	// The period starts where the history of every bank is available, so a
	// bank that returns less history doesn't drag the averages down.
	start := from
	for i, bank := range banks {
		var earliest time.Time
		for _, tx := range bank.Transactions {
			date, ok := tx.Date()
			if !ok || date.Before(from) || !date.Before(to) {
				continue
			}
			if earliest.IsZero() || date.Before(earliest) {
				earliest = date
			}
			inWindow = append(inWindow, dated{date: date, bank: i, tx: tx})
		}
		if bankStart := historyStart(earliest, from, to); bankStart.After(start) {
			start = bankStart
		}
	}

	p := &period{
		start:  start,
		end:    to,
		totals: map[string]float64{},
	}
	for m := start; m.Before(to); m = m.AddDate(0, 1, 0) {
		p.months++
	}
	if p.months == 0 {
		p.months = 1
	}

	for _, item := range inWindow {
		tx, bank := item.tx, banks[item.bank]
		c := Classified{
			Date:        item.date.Format(time.DateOnly),
			Amount:      tx.Amount,
			Currency:    tx.Currency,
			Description: strings.TrimSpace(tx.Description),
			Counterpart: strings.TrimSpace(tx.CounterpartDescription),
			Bank:        bank.ProviderKey,
			Account:     accountIban(bank, tx),
			Category:    tx.E1(),
		}
		if c.Category != "" {
			c.Confidence = tx.Category.E1.Confidence
		}
		other, ownAccount := bankOf[NormalizeIban(tx.CounterpartAccountNumber)]
		attribute, hasAttribute := attributeOf[c.Category]
		switch {
		case tx.Currency != "" && !strings.EqualFold(tx.Currency, "EUR"):
			c.Excluded = ExcludedForeignCurrency
		case ownAccount && other != item.bank:
			// money moved between the user's own banks is neither income
			// nor an expense
			c.Excluded = ExcludedOwnTransfer
		case c.Category == "":
			c.Excluded = ExcludedUncategorized
		case c.Confidence < opts.MinConfidence:
			c.Excluded = ExcludedLowConfidence
		case item.date.Before(start):
			c.Excluded = ExcludedBeforePeriod
		case !hasAttribute:
			c.Excluded = ExcludedNoAttribute
		default:
			c.Credential, c.Attribute = attribute[0], attribute[1]
			p.totals[c.Category] += tx.Amount
		}
		p.transactions = append(p.transactions, c)
	}
	slices.SortStableFunc(p.transactions, func(a, b Classified) int {
		return strings.Compare(b.Date, a.Date)
	})
	return p
}

// accountIban returns the IBAN of the account a transaction is on.
func accountIban(bank Bank, tx enablenow.Transaction) string {
	for _, account := range bank.Accounts {
		if account.Id == tx.AccountId && account.Id != "" {
			return NormalizeIban(account.Iban)
		}
	}
	return NormalizeIban(tx.AccountNumber)
}

// historyStart is the first full month of a bank history that starts at
// earliest. When the history starts after the window does, the first month is
// only partially covered; it is skipped so it doesn't drag the averages down.
func historyStart(earliest, from, to time.Time) time.Time {
	if earliest.IsZero() {
		return from
	}
	firstMonth := time.Date(earliest.Year(), earliest.Month(), 1, 0, 0, 0, 0, time.UTC)
	if !firstMonth.After(from) {
		return from
	}
	if earliest.After(firstMonth) && firstMonth.AddDate(0, 1, 0).Before(to) {
		return firstMonth.AddDate(0, 1, 0)
	}
	return firstMonth
}

// roundAmount rounds a euro amount to the nearest multiple of step.
func roundAmount(amount float64, step int) string {
	s := float64(step)
	return fmt.Sprint(int64(math.Round(amount/s) * s))
}

// NormalizeIban removes spaces and upper-cases an IBAN.
func NormalizeIban(iban string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(iban), " ", ""))
}
